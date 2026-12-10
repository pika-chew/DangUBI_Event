package event

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

func NewPublisherFromEnv(ctx context.Context) (Publisher, error) {
	queueURL := strings.TrimSpace(os.Getenv("USER_EVENTS_QUEUE_URL"))
	if queueURL == "" {
		return Publisher{}, errors.New("USER_EVENTS_QUEUE_URL is required")
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return Publisher{}, err
	}
	return NewPublisher(sqs.NewFromConfig(cfg), queueURL), nil
}
