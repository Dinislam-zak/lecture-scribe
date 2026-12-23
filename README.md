# Генератор конспектов лекций (vvot16)

Веб-приложение: по публичной ссылке на видеозапись лекции (MP4) с Яндекс Диска
асинхронно формирует конспект в PDF. Развёртывается в Yandex Cloud одной
командой `terraform apply`.

Архитектура: [ARCHITECTURE.md](ARCHITECTURE.md).

## Использованные сервисы Yandex Cloud

- Yandex API Gateway — публичный HTTPS-вход.
- Yandex Serverless Containers — веб-приложение и воркер конвейера.
- Yandex Message Queue — единая очередь задач + DLQ.
- Yandex Managed Service for YDB (serverless) — состояние задач.
- Yandex Object Storage — приватный бакет для файлов и PDF.
- Yandex SpeechKit — асинхронное распознавание речи.
- Yandex AI Studio (YandexGPT Lite / Pro) — формирование конспекта.
- Yandex Lockbox — хранение S3-ключей.
- Yandex Container Registry — образы контейнеров.
- Yandex IAM / Resource Manager — сервисный аккаунт, роли, каталог.

## Требования

- Yandex Cloud CLI (`yc`), настроенный на облако/каталог.
- Terraform >= 1.5.
- Docker (запущен, доступен из WSL).
- Активный биллинг-аккаунт Yandex Cloud.

## Развёртывание

```bash
cd terraform
cp terraform.tfvars.example terraform.tfvars   # при необходимости поправить cloud_id/folder_id/prefix
export YC_TOKEN=$(yc iam create-token)
terraform init
terraform apply
```

Terraform создаст все ресурсы, соберет Docker-образы web и worker, запушит их
в Container Registry и поднимет контейнеры, триггер очереди и API Gateway.

После apply:
```bash
terraform output web_url
```
Открыть этот HTTPS-адрес в браузере.

## Использование

1. На главной странице ввести название лекции и публичную ссылку на MP4 с Яндекс Диска.
2. После отправки — редирект на список задач.
3. Обновлять список вручную; по статусе «Успешно завершено» появится ссылка «Скачать PDF».

## Тестирование

Позитивные: создание задачи, просмотр списка, скачивание PDF, несколько задач
подряд, смена статусов, параллельная обработка двух задач.
Негативные: некорректная ссылка, пустые обязательные поля, недоступная ссылка.
Все сценарии проверяются через веб-интерфейс; статусы обновляются по F5.

## Удаление ресурсов

```bash
cd terraform
export YC_TOKEN=$(yc iam create-token)
terraform destroy
```

## Примечания

- Бакет приватный; PDF выдаётся по подписанной ссылке (TTL 15 мин).
- Временные файлы удаляются после обработки; lifecycle-правило на префиксе `tmp/` — 1 день.
- Секреты (S3-ключи) хранятся в Lockbox и не выводятся в `terraform plan/apply`.
- Префикс всех ресурсов: `vvot16` (переменная `prefix`).