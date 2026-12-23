package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const metadataURL = "http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token"

var (
	mu       sync.Mutex
	token    string
	expireAt time.Time
)

func Token(ctx context.Context) (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if token != "" && time.Now().Before(expireAt.Add(-time.Minute)) {
		return token, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata service вернул %d", resp.StatusCode)
	}
	var data struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	token = data.AccessToken
	expireAt = time.Now().Add(time.Duration(data.ExpiresIn) * time.Second)
	return token, nil
}