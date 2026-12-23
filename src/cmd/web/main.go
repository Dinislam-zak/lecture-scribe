package main

import (
	"context"
	"embed"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"vvot16/lecture-notes/internal/config"
	"vvot16/lecture-notes/internal/queue"
	"vvot16/lecture-notes/internal/storage"
	"vvot16/lecture-notes/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

var (
	indexTpl = template.Must(template.ParseFS(templateFS, "templates/base.html", "templates/index.html"))
	jobsTpl  = template.Must(template.ParseFS(templateFS, "templates/base.html", "templates/jobs.html"))
)

var statusRU = map[string]string{
	"queued":     "В очереди",
	"processing": "В обработке",
	"done":       "Успешно завершено",
	"error":      "Ошибка",
}

var msk = time.FixedZone("MSK", 3*60*60)

type server struct {
	repo  *store.Repo
	s3    *storage.Client
	queue *queue.Client
}

func main() {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	repo, err := store.New(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	if err := repo.EnsureTable(ctx); err != nil {
		log.Fatal(err)
	}
	q, err := queue.New(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	s := &server{repo: repo, s3: storage.New(cfg), queue: q}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("POST /jobs", s.createJob)
	mux.HandleFunc("GET /jobs", s.listJobs)
	mux.HandleFunc("GET /download/{id}", s.download)

	log.Printf("web listening on :%s", cfg.Port)
	log.Fatal(http.ListenAndServe(":"+cfg.Port, mux))
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	render(w, indexTpl, http.StatusOK, map[string]any{})
}

func (s *server) createJob(w http.ResponseWriter, r *http.Request) {
	title := strings.TrimSpace(r.FormValue("title"))
	url := strings.TrimSpace(r.FormValue("url"))
	if title == "" || url == "" {
		render(w, indexTpl, http.StatusBadRequest, map[string]any{
			"Error": "Заполните оба обязательных поля: название лекции и ссылку на видео.",
			"Title": title,
			"URL":   url,
		})
		return
	}
	id, err := s.repo.CreateJob(r.Context(), title, url)
	if err != nil {
		http.Error(w, "Не удалось создать задачу.", http.StatusInternalServerError)
		return
	}
	if err := s.queue.SendJob(r.Context(), id, 0, 0); err != nil {
		_ = s.repo.SetError(r.Context(), id, "Не удалось поставить задачу в очередь. Попробуйте создать задачу ещё раз.")
	}
	http.Redirect(w, r, "/jobs", http.StatusSeeOther)
}

type jobView struct {
	CreatedStr string
	ID         string
	Title      string
	SourceURL  string
	URLSafe    bool
	Status     string
	StatusRU   string
	Error      string
	Done       bool
}

func (s *server) listJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.repo.ListJobs(r.Context())
	if err != nil {
		http.Error(w, "Не удалось получить список задач.", http.StatusInternalServerError)
		return
	}
	views := make([]jobView, 0, len(jobs))
	for _, j := range jobs {
		views = append(views, jobView{
			CreatedStr: j.CreatedAt.In(msk).Format("02.01.2006 15:04"),
			ID:         j.ID,
			Title:      j.Title,
			SourceURL:  j.SourceURL,
			URLSafe:    strings.HasPrefix(j.SourceURL, "http://") || strings.HasPrefix(j.SourceURL, "https://"),
			Status:     j.Status,
			StatusRU:   statusRU[j.Status],
			Error:      j.Error,
			Done:       j.Status == "done",
		})
	}
	render(w, jobsTpl, http.StatusOK, map[string]any{"Jobs": views})
}

func (s *server) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.repo.GetJob(r.Context(), id)
	if err != nil {
		http.Error(w, "Ошибка чтения задачи.", http.StatusInternalServerError)
		return
	}
	if job == nil {
		http.Error(w, "Задача не найдена.", http.StatusNotFound)
		return
	}
	if job.Status != "done" || job.PDFKey == "" {
		http.Error(w, "PDF ещё не готов или задача завершилась с ошибкой.", http.StatusNotFound)
		return
	}
	url, err := s.s3.PresignGet(r.Context(), job.PDFKey, 15*time.Minute)
	if err != nil {
		http.Error(w, "Не удалось сформировать ссылку на PDF.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, url, http.StatusFound)
}

func render(w http.ResponseWriter, tpl *template.Template, status int, data map[string]any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := tpl.ExecuteTemplate(w, "base.html", data); err != nil {
		log.Printf("template error: %v", err)
	}
}