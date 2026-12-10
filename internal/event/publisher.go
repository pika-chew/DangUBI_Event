package event

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

const (
	userCreated          = "USER_CREATED"
	vehicleLinkRequested = "VEHICLE_LINK_REQUESTED"
	timestampLayout      = "2006-01-02T15:04:05.000Z"
)

type queueClient interface {
	SendMessage(context.Context, *sqs.SendMessageInput, ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
}

type Publisher struct {
	client   queueClient
	queueURL string
}

func NewPublisher(client queueClient, queueURL string) Publisher {
	return Publisher{client: client, queueURL: queueURL}
}

type message struct {
	Version    int    `json:"version"`
	ID         string `json:"eventId"`
	Type       string `json:"eventType"`
	Sub        string `json:"sub"`
	OccurredAt string `json:"occurredAt"`
}

func (p Publisher) publish(ctx context.Context, id, eventType, sub string) error {
	body, err := json.Marshal(message{
		Version: 1, ID: id, Type: eventType, Sub: sub,
		OccurredAt: time.Now().UTC().Format(timestampLayout),
	})
	if err != nil {
		return fmt.Errorf("encode user event: %w", err)
	}
	_, err = p.client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:               aws.String(p.queueURL),
		MessageBody:            aws.String(string(body)),
		MessageGroupId:         aws.String(sub),
		MessageDeduplicationId: aws.String(id),
	})
	if err != nil {
		return fmt.Errorf("send user event: %w", err)
	}
	return nil
}
