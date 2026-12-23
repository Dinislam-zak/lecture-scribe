package stt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vvot16/lecture-notes/internal/apperr"
)

const (
	recognizeURL = "https://stt.api.cloud.yandex.net/stt/v3/recognizeFileAsync"
	recognitionURL = "https://stt.api.cloud.yandex.net/stt/v3/getRecognition"
	operationURL = "https://operation.api.cloud.yandex.net/operations/"
)

type TokenFunc func(context.Context) (string, error)

type Client struct {
	token TokenFunc
	http  *http.Client
}

func New(token TokenFunc) *Client {
	return &Client{token: token, http: &http.Client{Timeout: 120 * time.Second}}
}

func (c *Client) auth(ctx context.Context, req *http.Request) error {
	t, err := c.token(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t)
	return nil
}

func (c *Client) RecognizeFileAsync(ctx context.Context, audioURL string) (string, error) {
	body := map[string]any{
		"uri": audioURL,
		"recognition_model": map[string]any{
			"model": "general",
			"audio_format": map[string]any{
				"container_audio": map[string]any{"container_audio_type": "WAV"},
			},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, recognizeURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := c.auth(ctx, req); err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", apperr.FromStatus(resp.StatusCode, "Ошибка запуска распознавания речи.")
	}
	var data struct {
		ID          string `json:"id"`
		OperationID string `json:"operation_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	if data.ID != "" {
		return data.ID, nil
	}
	return data.OperationID, nil
}

type OpError struct {
	Code    int
	Message string
}

type Operation struct {
	Done  bool
	Error *OpError
}

func (c *Client) GetOperation(ctx context.Context, opID string) (Operation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, operationURL+opID, nil)
	if err != nil {
		return Operation{}, err
	}
	if err := c.auth(ctx, req); err != nil {
		return Operation{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Operation{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Operation{}, apperr.FromStatus(resp.StatusCode, "Ошибка получения статуса распознавания.")
	}
	var raw struct {
		Done  bool `json:"done"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return Operation{}, err
	}
	op := Operation{Done: raw.Done}
	if raw.Error != nil {
		op.Error = &OpError{Code: raw.Error.Code, Message: raw.Error.Message}
	}
	return op, nil
}

type recognitionLine struct {
	Result struct {
		Final struct {
			Alternatives []struct {
				Text string `json:"text"`
			} `json:"alternatives"`
		} `json:"final"`
	} `json:"result"`
}

func (c *Client) Recognition(ctx context.Context, opID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, recognitionURL+"?operation_id="+opID, nil)
	if err != nil {
		return "", err
	}
	if err := c.auth(ctx, req); err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", apperr.FromStatus(resp.StatusCode, "Ошибка получения текста распознавания.")
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var parts []string
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var lr recognitionLine
		if err := json.Unmarshal(line, &lr); err != nil {
			continue
		}
		if len(lr.Result.Final.Alternatives) > 0 {
			t := strings.TrimSpace(lr.Result.Final.Alternatives[0].Text)
			if t != "" {
				parts = append(parts, t)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return strings.Join(parts, " "), nil
}