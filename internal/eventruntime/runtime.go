package eventruntime

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/pika-chew/DangUBI_Event/internal/userevent"
)

func NewPublisher(ctx context.Context) (userevent.Publisher, error) {
	queueURL := strings.TrimSpace(os.Getenv("USER_EVENTS_QUEUE_URL"))
	if queueURL == "" {
		return userevent.Publisher{}, errors.New("USER_EVENTS_QUEUE_URL is required")
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return userevent.Publisher{}, err
	}
	return userevent.NewPublisher(sqs.NewFromConfig(cfg), queueURL), nil
}
