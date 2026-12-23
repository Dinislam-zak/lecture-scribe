package queue

import (
	"context"
	"encoding/json"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"vvot16/lecture-notes/internal/config"
)

type Client struct {
	client *sqs.Client
	url    string
}

func New(ctx context.Context, c config.Config) (*Client, error) {
	cfg := aws.Config{
		Region:       "ru-central1",
		Credentials:  credentials.NewStaticCredentialsProvider(c.S3AccessKeyID, c.S3SecretAccessKey, ""),
		BaseEndpoint: aws.String(c.YMQEndpoint),
	}
	client := sqs.NewFromConfig(cfg)
	out, err := client.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(c.QueueName)})
	if err != nil {
		return nil, err
	}
	return &Client{client: client, url: aws.ToString(out.QueueUrl)}, nil
}

func (c *Client) SendJob(ctx context.Context, jobID string, attempt int, delaySeconds int32) error {
	body, err := json.Marshal(map[string]any{"job_id": jobID, "attempt": attempt})
	if err != nil {
		return err
	}
	_, err = c.client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:     aws.String(c.url),
		MessageBody:  aws.String(string(body)),
		DelaySeconds: delaySeconds,
	})
	return err
}