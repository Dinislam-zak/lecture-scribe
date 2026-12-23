package disk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"vvot16/lecture-notes/internal/apperr"
)

const apiBase = "https://cloud-api.yandex.net/v1/disk/public/resources"

type Meta struct {
	Type     string `json:"type"`
	MimeType string `json:"mime_type"`
	Size     int64  `json:"size"`
	Name     string `json:"name"`
}

func ValidHost(u *url.URL) bool {
	if u == nil {
		return false
	}
	switch u.Hostname() {
	case "disk.yandex.ru", "disk.yandex.com", "yadi.sk", "disk.360.yandex.ru":
		return u.Scheme == "https" || u.Scheme == "http"
	}
	return false
}

func FetchMeta(ctx context.Context, publicURL string) (Meta, error) {
	q := url.Values{"public_key": {publicURL}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"?"+q.Encode(), nil)
	if err != nil {
		return Meta{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Meta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := "Не удалось получить метаинформацию файла."
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
			msg = "Файл по ссылке недоступен."
		} else if resp.StatusCode == http.StatusBadRequest {
			msg = "Ссылка на видеофайл некорректна."
		}
		return Meta{}, apperr.FromStatus(resp.StatusCode, msg)
	}
	var m Meta
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

func DownloadHref(ctx context.Context, publicURL string) (string, error) {
	q := url.Values{"public_key": {publicURL}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/download?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", apperr.FromStatus(resp.StatusCode, "Файл по ссылке недоступен.")
	}
	var data struct {
		Href string `json:"href"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	if data.Href == "" {
		return "", apperr.Permanent{Msg: "Яндекс Диск не вернул ссылку на скачивание."}
	}
	return data.Href, nil
}

func Download(ctx context.Context, href, dst string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, href, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apperr.FromStatus(resp.StatusCode, "Не удалось скачать видеофайл.")
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return apperr.Permanent{Msg: fmt.Sprintf("Файл слишком большой: максимум %d ГБ.", maxBytes>>30)}
	}
	return nil
}