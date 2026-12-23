# Архитектура: Генератор конспектов лекций (vvot16)

Веб-приложение по публичной ссылке на видеозапись лекции (MP4) с Яндекс Диска
асинхронно формирует конспект в PDF. Развёртывается в Yandex Cloud одной
командой `terraform apply`.

## 1. Диаграмма компонентов

```mermaid
flowchart LR
    user(["Пользователь (браузер)"])
    disk(["Яндекс Диск: public API + файл"])

    subgraph yc["Yandex Cloud, каталог vvot16"]
        gw["API Gateway<br/>vvot16-gw<br/>публичный HTTPS"]
        web["Serverless Container<br/>vvot16-web<br/>форма, список, /download"]
        worker["Serverless Container<br/>vvot16-worker<br/>конвейер + ffmpeg"]
        trig["YMQ-триггер<br/>vvot16-jobs-trigger<br/>batch_size=1"]
        q["Message Queue<br/>vvot16-jobs"]
        dlq["Message Queue<br/>vvot16-dlq"]
        ydb[("YDB serverless<br/>vvot16-db<br/>таблица jobs")]
        s3[("Object Storage<br/>vvot16-notes (приватный)<br/>tmp/ и pdf/")]
        stt["SpeechKit<br/>асинхронное распознавание v3"]
        llm["AI Studio<br/>YandexGPT Lite / Pro"]
        lock["Lockbox<br/>vvot16-s3-keys"]
        reg["Container Registry<br/>vvot16-registry"]
        sa["IAM: сервисный аккаунт<br/>vvot16-sa"]
    end

    user -- "HTTPS" --> gw
    gw -- "invoke" --> web
    web -- "INSERT/SELECT jobs (IAM)" --> ydb
    web -- "SendMessage {job_id}" --> q
    web -- "presigned GET pdf/{id}.pdf" --> s3
    q --> trig
    trig -- "POST / (батч=1)" --> worker
    q -. "redrive, receiveCount>=3" .-> dlq
    worker -- "stage/status/error (IAM)" --> ydb
    worker -- "PUT/GET/DELETE tmp/, PUT pdf/" --> s3
    worker -- "continuation и retry" --> q
    worker -- "метаинформация + скачивание" --> disk
    worker -- "recognizeFileAsync / getRecognition (IAM)" --> stt
    stt -- "скачивание аудио по presigned URL" --> s3
    worker -- "completion (IAM)" --> llm
    lock -. "секреты в env" .-> web
    lock -. "секреты в env" .-> worker
    reg -. "образы" .-> web
    reg -. "образы" .-> worker
    sa -. "IAM-токен через metadata" .-> web
    sa -. "IAM-токен через metadata" .-> worker
```

## 2. Диаграммы последовательности

Все запросы пользователя проходят через API Gateway по HTTPS (на диаграммах
опущен для читаемости).

### 2.1. Создание задачи пользователем (FR01–FR03)

```mermaid
sequenceDiagram
    actor U as Пользователь
    participant W as vvot16-web
    participant DB as YDB jobs
    participant Q as YMQ vvot16-jobs

    U->>W: GET /
    W-->>U: форма (название, ссылка)
    U->>W: POST /jobs (title, url)
    alt хотя бы одно поле пустое
        W-->>U: 400, форма с сообщением об обязательных полях
    else оба поля заполнены
        W->>DB: INSERT job_id, created_at, title, url, status=queued
        W->>Q: SendMessage {job_id, attempt:0}
        W-->>U: 303 Redirect на /jobs
        U->>W: GET /jobs
        W->>DB: SELECT * ORDER BY created_at DESC
        W-->>U: список задач, новая задача «В очереди»
    end
```

### 2.2. Фоновая обработка до готового PDF (FR04–FR12)

```mermaid
sequenceDiagram
    participant Q as YMQ vvot16-jobs
    participant T as Триггер
    participant W as vvot16-worker
    participant DB as YDB
    participant D as Яндекс Диск
    participant S3 as Object Storage
    participant ST as SpeechKit
    participant L as AI Studio

    Q->>T: сообщение {job_id}
    T->>W: POST / (батч=1)
    W->>DB: status=processing, stage=new
    W->>D: GET meta по public_key
    D-->>W: type=file, mime_type=video/mp4
    W->>D: GET download href, скачивание видео
    W->>W: ffmpeg: WAV mono 16 кГц, чанки по 45 мин
    W->>S3: PUT tmp/{id}/audio/chunk_*.wav
    W->>ST: recognizeFileAsync(presigned URL) x N
    ST-->>W: operation_id x N
    W->>DB: stage=transcribing, stt_ops
    loop поллинг с интервалом 15 с, пока есть бюджет времени
        W->>ST: GET operation
        ST-->>W: done / not done
    end
    alt бюджет исчерпан, распознавание не завершено
        W->>Q: SendMessage {job_id}, Delay=10 с
        W-->>T: 200 (ack)
        Note over Q,W: следующий вызов продолжает со stage=transcribing
    else все операции завершены
        W->>ST: getRecognition x N
        ST-->>W: текст лекции
        W->>S3: PUT tmp/{id}/transcript.txt
        W->>L: map: саммари кусков (yandexgpt-lite)
        W->>L: reduce: итоговый конспект (yandexgpt)
        W->>W: go-pdf/fpdf: PDF (название + конспект)
        W->>S3: PUT pdf/{id}.pdf
        W->>DB: status=done, pdf_key
        W->>S3: DELETE tmp/{id}/*
        W-->>T: 200 (ack)
    end
```

## 3. Асинхронная обработка

Веб-контейнер делает только «принять → записать в YDB → положить в очередь → редирект»,
никакой тяжёлой работы в запросе пользователя нет. Обработку выполняет
отдельный контейнер-воркер, вызываемый YMQ-триггером. Очередь `vvot16-jobs` —
единая входная очередь всех пользователей (FR02); декомпозиция на стадии
внутренняя, отдельных входных очередей нет.

### Стадии конвейера и почему так

Стадия хранится в поле `stage` таблицы `jobs`:

| Стадия | Что делает | Почему выделена |
|---|---|---|
| `new` (prepare) | валидация ссылки, скачивание MP4, ffmpeg → WAV mono, чанки, загрузка в S3, запуск async STT | самая тяжёлая по I/O и CPU; отделена от ожидания STT |
| `transcribing` | поллинг операций SpeechKit, сборка текста | ожидание внешнее и долгое; нельзя блокировать инстанс дольше таймаута |
| `text_ready` (summarize) | map-reduce через YandexGPT, рендер PDF, публикация, очистка tmp | зависимая от LLM стадия; изолированный повтор при сбое |
| `done` | терминальная | — |

Ключевой приём — **continuation-сообщения**: у серверлес-контейнера жёсткий
лимит времени выполнения (600 с). Воркер работает с мягким бюджетом ~540 с;
если работа не закончена, он сохраняет прогресс в YDB/S3, отправляет в ту же
очередь новое сообщение `{job_id}` (для ожидания STT — с задержкой 10 с) и
штатно завершает вызов (ack). Следующий вызов продолжает с сохранённой стадии.
Так суммарное время обработки не ограничено таймаутом одного вызова, при этом
каждый вызов короткоживущий и дешёвый.

### Параллельная обработка ≥2 задач (NFR01)

Триггер настроен с `batch_size=1`: каждое сообщение — отдельный вызов
контейнера. Concurrency контейнера = 1, поэтому два сообщения одновременно
обрабатываются двумя независимыми инстансами воркера (масштабирование
серверлес-контейнеров). Веб-контейнер отдельный и не блокируется обработкой.
Стадии разных задач не пересекаются: все артефакты изолированы по `job_id`.

## 4. Состояние и файлы

### YDB (состояние задач)

Serverless-БД `vvot16-db`, таблица `jobs` (создаётся приложением идемпотентно
при старте):

| Колонка | Тип | Назначение |
|---|---|---|
| `job_id` | Utf8, PK | UUID задачи |
| `created_at` | Timestamp | создание (UTC), отображение в MSK |
| `title` | Utf8 | название лекции |
| `source_url` | Utf8 | ссылка Яндекс Диска |
| `status` | Utf8 | `queued` / `processing` / `done` / `error` |
| `stage` | Utf8 | стадия конвейера |
| `error` | Utf8? | текст ошибки на русском |
| `pdf_key` | Utf8? | ключ PDF в бакете |
| `stt_ops` | Utf8? | JSON-список operation_id распознавания |

Статусы для UI: `queued`→«В очереди», `processing`→«В обработке»,
`done`→«Успешно завершено», `error`→«Ошибка». Список — SELECT с сортировкой
по `created_at DESC` (FR15), актуальность — при каждой загрузке страницы (FR16).
Записи не удаляются (FR18).

### Object Storage (файлы)

Приватный бакет `vvot16-notes`:

- `tmp/{job_id}/video.mp4`, `tmp/{job_id}/audio/chunk_*.wav`,
  `tmp/{job_id}/transcript.txt` — временные;
- `pdf/{job_id}.pdf` — итоговый документ, имя однозначно связывает PDF с
  задачей (FR11), хранится бессрочно (FR18).

**Приватность (NFR03):** ACL `private`, анонимный доступ на чтение/листинг
запрещён, публичных bucket policy нет. Доступ — только от сервисного
аккаунта: контейнеры получают статические S3-ключи из Lockbox, SpeechKit
скачивает аудио по presigned URL (12 ч), созданному воркером.

**Временные файлы (FR17):** удаляются явно при переходе задачи в терминальный
статус (и при ошибке). Страховка — lifecycle-правило бакета: expiration 1 день
для префикса `tmp/`. Явное удаление — основная гарантия, lifecycle закрывает
случай падения воркера между стадиями.

### Авторизованная выдача PDF

Ссылка в списке задач ведёт на `GET /download/{job_id}` веб-контейнера и
активна только при статусе «Успешно завершено» (FR14). Обработчик проверяет
статус в YDB, генерирует presigned GET-URL на `pdf/{job_id}.pdf` (TTL 15 мин)
и отвечает 302. Бакет остаётся приватным: скачать может только имеющий
свежую подписанную ссылку, прямые анонимные запросы к бакету отвергаются.

## 5. Сбои и повторные попытки

- **Бизнес-ошибки** (некорректная ссылка, файл недоступен/удалён, не MP4,
  слишком большой файл, ошибка распознавания/LLM) — немедленный терминальный
  статус «Ошибка» с русским сообщением (FR12), очистка `tmp/`, ack сообщения.
  Ретраи бессмысленны.
- **Временные сбои** (сеть, 5xx, троттлинг) — воркер переотправляет сообщение
  с `attempt+1` и задержкой 30 с; после 3 попыток — «Ошибка».
- **Падение инстанса** (OOM, kill по таймауту) — сообщение не ack-ается и
  возвращается в очередь после visibility timeout (900 с > 600 с таймаута,
  поэтому двойной обработки при штатной работе нет). Счётчик
  `ApproximateReceiveCount` ≥ 3 → воркер фиксирует «Ошибка» и ack-ает.
  DLQ `vvot16-dlq` (redrive maxReceiveCount=3) — страховка и наблюдаемость.
- **Идемпотентность**: стадия `new` при повторе выполняется заново целиком;
  `transcribing` продолжается по сохранённым operation_id; `summarize` — по
  сохранённому transcript. Повторная доставка не ломает задачу.

## 6. Ограничения сервисов и как они учтены

| Ограничение | Значение | Решение |
|---|---|---|
| Таймаут серверлес-контейнера | 600 с | мягкий бюджет 540 с + continuation-сообщения (раздел 3) |
| SpeechKit async: длительность аудио | ≤ 4 ч на файл | чанки по 45 мин |
| SpeechKit async: размер файла | ≤ 1 ГБ | чанк WAV mono 16 кГц ≈ 86 МБ |
| SpeechKit: форматы | LPCM/WAV, OggOpus, MP3; AAC из MP4 не принимается | ffmpeg → WAV LPCM |
| SpeechKit: тарификация каналов | округление вверх до чётного | моно (1 канал) — в 2 раза дешевле стерео |
| SpeechKit sync | ≤ 30 с | не используется, только async |
| Размер видео / диск контейнера | /tmp ограничен памятью (воркер 2 ГБ) | потоковое скачивание, лимит видео 1 ГБ, удаление видео сразу после ffmpeg |
| YandexGPT: контекст | 32k токенов | map-reduce: куски ~7 тыс. символов → саммари → финальный синтез |
| YMQ | сообщение ≤ 256 КБ, Delay ≤ 900 с | сообщения — только {job_id, attempt}; задержки 10–30 с |
| YDB serverless | холодный старт | допустимо: UI и воркер не чувствительны к секундам |

## 7. Обоснование выбора сервисов (NFR06)

| Сервис | Зачем и почему именно он |
|---|---|
| API Gateway | публичный HTTPS из коробки (NFR02), нативная интеграция с серверлес-контейнерами, не нужен свой TLS/домен |
| Serverless Containers (web) | UI+API одним образом, платим за вызовы, нет серверов |
| Serverless Containers (worker) | ffmpeg и шрифты в образе; 600 с таймаут покрывают стадию; масштабируется по сообщениям. Cloud Functions не выбраны: кастомный образ с бинарными зависимостями проще и единообразнее, чем упаковка ffmpeg в функцию |
| Message Queue | единая входная очередь (FR02), развязка веба и воркера, ретраи через visibility timeout, DLQ, параллельное масштабирование |
| YDB serverless | бессрочное хранение записей задач (FR18), SQL-сортировка, без серверов и фиксированной платы |
| Object Storage | дешёвое хранение файлов, приватность, lifecycle для tmp (FR17), presigned URL для выдачи |
| SpeechKit | единственный разрешённый распознаватель; async-режим для длинных лекций |
| AI Studio (YandexGPT) | конспект вместо дословной расшифровки (FR08); lite — для потоковых саммари кусков (дёшево), Pro — для финального связного текста (качество) |
| Lockbox | S3-ключи вне кода и state-выводов (FR22–23), проброс в env контейнеров |
| Container Registry | хранение образов web/worker, сборка внутри terraform apply |
| IAM | один SA `vvot16-sa` с ролями ydb.editor, ymq.admin, storage.editor, ai.speechkit-stt.user, ai.languageModels.user, lockbox.payloadViewer, serverless-containers.invoker; доступ контейнеров к YDB/SpeechKit/LLM — по IAM-токену из metadata, без долгоживущих секретов |
| Resource Manager | каталог vvot16 — граница ресурсов и биллинга |

VPC не используется: YDB, YMQ, S3, SpeechKit, AI Studio доступны через
публичные endpoint'ы, контейнерам привязка к сети не нужна. Cloud Functions
не используются (см. выше).

Язык реализации — Go: статический бинарь без рантайма, образ ~80 МБ и
холодный старт десятки миллисекунд (заметно для отзывчивости веб-формы).
PDF с кириллицей — go-pdf/fpdf со встроенным TTF-шрифтом DejaVu.

## 8. Соответствие требованиям

- FR01–FR03: форма, серверная проверка заполненности, единая очередь, 303 на /jobs.
- FR04–FR12: конвейер разделов 3–5; валидация ссылки асинхронно по
  `mime_type=video/mp4` из API Диска; WAV mono; async STT; map-reduce LLM;
  PDF с названием; `pdf/{job_id}.pdf`; русские ошибки.
- FR13–FR16: страница /jobs, все поля, сортировка DESC, обновление по F5.
- FR17–FR18: раздел 4.
- FR19–FR24: переменные cloud_id/folder_id/prefix (default `vvot16`), имена
  `vvot16-*`, секреты только в Lockbox (sensitive, не в outputs), провайдер и
  docker-login используют `YC_TOKEN`.
- NFR01: раздел 3; NFR02: HTTPS API Gateway + presigned https; NFR03: приватный
  бакет; NFR04–NFR06: только перечисленные сервисы; NFR07: один
  `terraform apply` (сборка образов local-exec, тег = хэш исходников).

## 9. Развёртывание

`terraform apply` с `YC_TOKEN` в окружении: создаёт все ресурсы, собирает и
пушит образы в `vvot16-registry`, поднимает контейнеры, триггер и gateway.
Выход `web_url` — публичный HTTPS-адрес. Удаление — `terraform destroy`.
Подробности в README.md.