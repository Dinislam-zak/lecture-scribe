package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"vvot16/lecture-notes/internal/apperr"
	"vvot16/lecture-notes/internal/disk"
	"vvot16/lecture-notes/internal/llm"
	"vvot16/lecture-notes/internal/pdf"
	"vvot16/lecture-notes/internal/queue"
	"vvot16/lecture-notes/internal/storage"
	"vvot16/lecture-notes/internal/store"
	"vvot16/lecture-notes/internal/stt"
)

const (
	systemMap = "Сделай краткий структурированный конспект фрагмента лекции. Ответ ДОЛЖЕН БЫТЬ на том же языке, " +
		"на котором написан исходный текст (языке лекции). Выдели основные темы, определения, выводы. " +
		"Не пересказывай дословно. Верни только конспект фрагмента."
	systemReduce = "Ты составляешь связный конспект лекции. Ответ ДОЛЖЕН БЫТЬ на том же языке, на котором написан " +
		"исходный текст (языке лекции). Выдели основные темы, определения и выводы. Текст должен быть существенно " +
		"короче дословной расшифровки и не быть ею. Верни только конспект."
)
type sttOp struct {
	Op  string `json:"op"`
	Key string `json:"key"`
	Idx int    `json:"idx"`
}

type Worker struct {
	Repo          *store.Repo
	S3            *storage.Client
	Queue         *queue.Client
	STT           *stt.Client
	LLM           *llm.Client
	FontRegular   string
	FontBold      string
	MaxVideoBytes int64
	Budget        time.Duration
}

func (w *Worker) Process(ctx context.Context, jobID string, attempt, receiveCount int) {
	ctx, cancel := context.WithTimeout(ctx, w.Budget+20*time.Second)
	defer cancel()
	budget := time.Now().Add(w.Budget)

	job, err := w.Repo.GetJob(ctx, jobID)
	if err != nil {
		w.retryOrFail(ctx, jobID, attempt, err)
		return
	}
	if job == nil || job.Status == "done" || job.Status == "error" {
		return
	}
	if receiveCount >= 3 {
		w.fail(ctx, jobID, "Превышено число попыток обработки из-за сбоя воркера.")
		return
	}
	_ = w.Repo.SetProcessing(ctx, jobID)

	dir := filepath.Join(os.TempDir(), jobID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.retryOrFail(ctx, jobID, attempt, err)
		return
	}
	defer os.RemoveAll(dir)

	continued, err := w.run(ctx, job, dir, budget)
	if err != nil {
		w.retryOrFail(ctx, jobID, attempt, err)
		return
	}
	if continued {
		_ = w.Queue.SendJob(ctx, jobID, attempt, 10)
	}
}

func (w *Worker) run(ctx context.Context, job *store.Job, dir string, budget time.Time) (bool, error) {
	stage := job.Stage
	if stage == "" || stage == "new" {
		if err := w.prepare(ctx, job, dir); err != nil {
			return false, err
		}
		stage = "transcribing"
	}
	if stage == "transcribing" {
		done, err := w.waitTranscription(ctx, job, budget)
		if err != nil {
			return false, err
		}
		if !done {
			return true, nil
		}
		stage = "text_ready"
	}
	if stage == "text_ready" {
		if err := w.summarize(ctx, job); err != nil {
			return false, err
		}
	}
	return false, nil
}

func (w *Worker) prepare(ctx context.Context, job *store.Job, dir string) error {
	u, err := url.Parse(job.SourceURL)
	if err != nil || !disk.ValidHost(u) {
		return apperr.Permanent{Msg: "Ссылка на видеофайл некорректна: это не ссылка Яндекс Диска."}
	}
	meta, err := disk.FetchMeta(ctx, job.SourceURL)
	if err != nil {
		return err
	}
	if meta.Type != "file" {
		return apperr.Permanent{Msg: "Ссылка ведёт не на файл."}
	}
	if meta.MimeType != "video/mp4" {
		return apperr.Permanent{Msg: "Файл по ссылке не является видео в формате MP4."}
	}
	if meta.Size > w.MaxVideoBytes {
		return apperr.Permanent{Msg: fmt.Sprintf("Файл слишком большой: максимум %d ГБ.", w.MaxVideoBytes>>30)}
	}
	href, err := disk.DownloadHref(ctx, job.SourceURL)
	if err != nil {
		return err
	}
	videoPath := filepath.Join(dir, "video.mp4")
	if err := disk.Download(ctx, href, videoPath, w.MaxVideoBytes); err != nil {
		return err
	}
	audioDir := filepath.Join(dir, "audio")
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		return err
	}
	chunks, err := extractAudio(ctx, videoPath, audioDir)
	_ = os.Remove(videoPath)
	if err != nil {
		return apperr.Permanent{Msg: "Не удалось извлечь аудиодорожку из видео: " + err.Error()}
	}
	if len(chunks) == 0 {
		return apperr.Permanent{Msg: "В видео не найдена аудиодорожка."}
	}
	var ops []sttOp
	for i, chunk := range chunks {
		key := fmt.Sprintf("tmp/%s/audio/chunk_%03d.wav", job.ID, i)
		if err := w.uploadFile(ctx, key, chunk); err != nil {
			return err
		}
		audioURL, err := w.S3.PresignGet(ctx, key, 12*time.Hour)
		if err != nil {
			return err
		}
		opID, err := w.STT.RecognizeFileAsync(ctx, audioURL)
		if err != nil {
			return err
		}
		ops = append(ops, sttOp{Op: opID, Key: key, Idx: i})
		_ = os.Remove(chunk)
	}
	data, err := json.Marshal(ops)
	if err != nil {
		return err
	}
	if err := w.Repo.SetStage(ctx, job.ID, "transcribing", string(data)); err != nil {
		return err
	}
	job.STTOps = string(data)
	return nil
}

func (w *Worker) uploadFile(ctx context.Context, key, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return w.S3.PutObject(ctx, key, f, st.Size())
}

func extractAudio(ctx context.Context, videoPath, audioDir string) ([]string, error) {
	pattern := filepath.Join(audioDir, "chunk_%03d.wav")
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y", "-i", videoPath,
		"-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
		"-f", "segment", "-segment_time", "2700", "-reset_timestamps", "1",
		pattern)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, tail(string(out), 500))
	}
	chunks, err := filepath.Glob(filepath.Join(audioDir, "chunk_*.wav"))
	if err != nil {
		return nil, err
	}
	sort.Strings(chunks)
	return chunks, nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func (w *Worker) waitTranscription(ctx context.Context, job *store.Job, budget time.Time) (bool, error) {
	var ops []sttOp
	if err := json.Unmarshal([]byte(job.STTOps), &ops); err != nil {
		return false, apperr.Permanent{Msg: "Повреждены данные распознавания задачи."}
	}
	for {
		allDone := true
		for _, op := range ops {
			o, err := w.STT.GetOperation(ctx, op.Op)
			if err != nil {
				return false, err
			}
			if o.Error != nil {
				return false, apperr.Permanent{Msg: "Ошибка распознавания речи: " + o.Error.Message}
			}
			if !o.Done {
				allDone = false
			}
		}
		if allDone {
			break
		}
		if time.Now().After(budget) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(15 * time.Second):
		}
	}
	sort.Slice(ops, func(i, j int) bool { return ops[i].Idx < ops[j].Idx })
	var parts []string
	for _, op := range ops {
		text, err := w.STT.Recognition(ctx, op.Op)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	transcript := strings.Join(parts, "\n")
	if strings.TrimSpace(transcript) == "" {
		return false, apperr.Permanent{Msg: "Не удалось распознать речь в аудио."}
	}
	key := "tmp/" + job.ID + "/transcript.txt"
	if err := w.S3.PutObject(ctx, key, strings.NewReader(transcript), int64(len(transcript))); err != nil {
		return false, err
	}
	if err := w.Repo.SetStage(ctx, job.ID, "text_ready", ""); err != nil {
		return false, err
	}
	return true, nil
}

func (w *Worker) summarize(ctx context.Context, job *store.Job) error {
	key := "tmp/" + job.ID + "/transcript.txt"
	rc, err := w.S3.GetObject(ctx, key)
	if err != nil {
		return err
	}
	data, err := readAll(rc)
	rc.Close()
	if err != nil {
		return err
	}
	summaries, err := w.mapSummaries(ctx, string(data))
	if err != nil {
		return err
	}
	final, err := w.reduce(ctx, summaries)
	if err != nil {
		return err
	}
	pdfBytes, err := pdf.Render(job.Title, final, w.FontRegular, w.FontBold)
	if err != nil {
		return err
	}
	pdfKey := "pdf/" + job.ID + ".pdf"
	if err := w.S3.PutObject(ctx, pdfKey, bytes.NewReader(pdfBytes), int64(len(pdfBytes))); err != nil {
		return err
	}
	if err := w.Repo.SetDone(ctx, job.ID, pdfKey); err != nil {
		return err
	}
	_ = w.S3.DeletePrefix(ctx, "tmp/"+job.ID+"/")
	return nil
}

func readAll(rc interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(rc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (w *Worker) mapSummaries(ctx context.Context, transcript string) ([]string, error) {
	chunks := splitText(transcript, 7000)
	var summaries []string
	for _, ch := range chunks {
		s, err := w.LLM.Complete(ctx, "yandexgpt-lite", systemMap, ch, 1500)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s) != "" {
			summaries = append(summaries, s)
		}
	}
	if len(summaries) == 0 {
		return nil, apperr.Permanent{Msg: "Модель не вернула конспект."}
	}
	return summaries, nil
}

func (w *Worker) reduce(ctx context.Context, summaries []string) (string, error) {
	joined := strings.Join(summaries, "\n\n")
	if utf8.RuneCountInString(joined) <= 20000 {
		return w.LLM.Complete(ctx, "yandexgpt", systemReduce, joined+"\n\nСоставь итоговый конспект лекции.", 3000)
	}
	var intermediate []string
	for i := 0; i < len(summaries); i += 6 {
		end := min(i+6, len(summaries))
		batch := strings.Join(summaries[i:end], "\n\n")
		s, err := w.LLM.Complete(ctx, "yandexgpt", systemReduce, batch+"\n\nСожми в связный конспект.", 2000)
		if err != nil {
			return "", err
		}
		intermediate = append(intermediate, s)
	}
	return w.reduce(ctx, intermediate)
}

func splitText(text string, max int) []string {
	paras := strings.Split(text, "\n")
	var chunks []string
	var cur strings.Builder
	curLen := 0
	flush := func() {
		if cur.Len() > 0 {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curLen = 0
		}
	}
	for _, p := range paras {
		pl := utf8.RuneCountInString(p)
		if pl > max {
			flush()
			runes := []rune(p)
			for i := 0; i < len(runes); i += max {
				end := min(i+max, len(runes))
				chunks = append(chunks, string(runes[i:end]))
			}
			continue
		}
		if curLen+pl+1 > max {
			flush()
		}
		cur.WriteString(p)
		cur.WriteString("\n")
		curLen += pl + 1
	}
	flush()
	return chunks
}

func (w *Worker) retryOrFail(ctx context.Context, jobID string, attempt int, err error) {
	if apperr.IsPermanent(err) || attempt >= 3 {
		msg := err.Error()
		if !apperr.IsPermanent(err) {
			msg = "Превышено число попыток обработки: " + msg
		}
		w.fail(ctx, jobID, msg)
		return
	}
	_ = w.Queue.SendJob(ctx, jobID, attempt+1, 30)
}

func (w *Worker) fail(ctx context.Context, jobID, msg string) {
	_ = w.Repo.SetError(ctx, jobID, msg)
	_ = w.S3.DeletePrefix(ctx, "tmp/"+jobID+"/")
}