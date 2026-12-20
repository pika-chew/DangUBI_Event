package event

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

func NewPublisherFromEnv(ctx context.Context) (Publisher, error) {
	publisher, _, err := loadPublisherFromEnv(ctx)
	return publisher, err
}

func NewVehicleHandlerFromEnv(ctx context.Context) (VehicleHandler, error) {
	publisher, cfg, err := loadPublisherFromEnv(ctx)
	if err != nil {
		return VehicleHandler{}, err
	}
	tableName := strings.TrimSpace(os.Getenv("CUSTOMER_SCORE_TABLE_NAME"))
	return VehicleHandler{
		publisher: publisher,
		details:   NewVehicleDetailsHandler(dynamodb.NewFromConfig(cfg), tableName),
	}, nil
}

func loadPublisherFromEnv(ctx context.Context) (Publisher, aws.Config, error) {
	queueURL := strings.TrimSpace(os.Getenv("USER_EVENTS_QUEUE_URL"))
	if queueURL == "" {
		return Publisher{}, aws.Config{}, errors.New("USER_EVENTS_QUEUE_URL is required")
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return Publisher{}, aws.Config{}, err
	}
	return NewPublisher(sqs.NewFromConfig(cfg), queueURL), cfg, nil
}
