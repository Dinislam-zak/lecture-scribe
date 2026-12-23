package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"vvot16/lecture-notes/internal/apperr"
)

const completionURL = "https://llm.api.cloud.yandex.net/foundationModels/v1/completion"

type TokenFunc func(context.Context) (string, error)

type Client struct {
	folder string
	token  TokenFunc
	http   *http.Client
}

func New(folder string, token TokenFunc) *Client {
	return &Client{folder: folder, token: token, http: &http.Client{Timeout: 120 * time.Second}}
}

func (c *Client) Complete(ctx context.Context, model, system, user string, maxTokens int) (string, error) {
	body := map[string]any{
		"modelUri": "gpt://" + c.folder + "/" + model + "/latest",
		"completionOptions": map[string]any{
			"stream":      false,
			"temperature": 0.3,
			"maxTokens":   maxTokens,
		},
		"messages": []map[string]string{
			{"role": "system", "text": system},
			{"role": "user", "text": user},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, completionURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-folder-id", c.folder)
	t, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+t)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", apperr.FromStatus(resp.StatusCode, "Ошибка генерации конспекта.")
	}
	var data struct {
		Result struct {
			Alternatives []struct {
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
			} `json:"alternatives"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	if len(data.Result.Alternatives) == 0 {
		return "", apperr.Permanent{Msg: "Модель не вернула текст конспекта."}
	}
	return data.Result.Alternatives[0].Message.Text, nil
}