package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"vvot16/lecture-notes/internal/config"
	"vvot16/lecture-notes/internal/iam"
	"vvot16/lecture-notes/internal/llm"
	"vvot16/lecture-notes/internal/queue"
	"vvot16/lecture-notes/internal/storage"
	"vvot16/lecture-notes/internal/store"
	"vvot16/lecture-notes/internal/stt"
	"vvot16/lecture-notes/internal/worker"
)

type triggerEvent struct {
	Messages []struct {
		Details struct {
			Message struct {
				Body       string            `json:"body"`
				Attributes map[string]string `json:"attributes"`
			} `json:"message"`
		} `json:"details"`
	} `json:"messages"`
}

type jobMessage struct {
	JobID   string `json:"job_id"`
	Attempt int    `json:"attempt"`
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
	w := &worker.Worker{
		Repo:          repo,
		S3:            storage.New(cfg),
		Queue:         q,
		STT:           stt.New(iam.Token),
		LLM:           llm.New(cfg.FolderID, iam.Token),
		FontRegular:   "/usr/share/fonts/dejavu/DejaVuSans.ttf",
		FontBold:      "/usr/share/fonts/dejavu/DejaVuSans-Bold.ttf",
		MaxVideoBytes: 1 << 30,
		Budget:        540 * time.Second,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /", func(wr http.ResponseWriter, r *http.Request) {
		var event triggerEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			log.Printf("bad event: %v", err)
			wr.WriteHeader(http.StatusOK)
			return
		}
		for _, m := range event.Messages {
			var jm jobMessage
			if err := json.Unmarshal([]byte(m.Details.Message.Body), &jm); err != nil || jm.JobID == "" {
				log.Printf("bad message body: %q", m.Details.Message.Body)
				continue
			}
			receiveCount, _ := strconv.Atoi(m.Details.Message.Attributes["ApproximateReceiveCount"])
			w.Process(r.Context(), jm.JobID, jm.Attempt, receiveCount)
		}
		wr.Header().Set("Content-Type", "application/json")
		wr.WriteHeader(http.StatusOK)
		_, _ = wr.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /", func(wr http.ResponseWriter, _ *http.Request) {
		wr.WriteHeader(http.StatusOK)
	})

	log.Printf("worker listening on :%s", cfg.Port)
	log.Fatal(http.ListenAndServe(":"+cfg.Port, mux))
}