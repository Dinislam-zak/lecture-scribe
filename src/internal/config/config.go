package config

import (
	"fmt"
	"os"
)

type Config struct {
	YDBEndpoint       string
	YDBDatabase       string
	Bucket            string
	QueueName         string
	S3Endpoint        string
	YMQEndpoint       string
	S3AccessKeyID     string
	S3SecretAccessKey string
	FolderID          string
	Port              string
}

func required(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("не задана переменная окружения %s", name)
	}
	return v, nil
}

func optional(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func Load() (Config, error) {
	c := Config{
		YDBEndpoint: optional("YDB_ENDPOINT", "grpcs://ydb.serverless.yandexcloud.net:2135"),
		S3Endpoint:  optional("S3_ENDPOINT", "https://storage.yandexcloud.net"),
		YMQEndpoint: optional("YMQ_ENDPOINT", "https://message-queue.api.cloud.yandex.net"),
		FolderID:    os.Getenv("FOLDER_ID"),
		Port:        optional("PORT", "8080"),
	}
	var err error
	for _, f := range []struct {
		name string
		dst  *string
	}{
		{"YDB_DATABASE", &c.YDBDatabase},
		{"BUCKET", &c.Bucket},
		{"QUEUE_NAME", &c.QueueName},
		{"S3_ACCESS_KEY_ID", &c.S3AccessKeyID},
		{"S3_SECRET_ACCESS_KEY", &c.S3SecretAccessKey},
	} {
		if *f.dst, err = required(f.name); err != nil {
			return c, err
		}
	}
	return c, nil
}