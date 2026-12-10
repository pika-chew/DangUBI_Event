package main

import (
	"context"
	"log"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/pika-chew/DangUBI_Event/internal/event"
)

func main() {
	publisher, err := event.NewPublisherFromEnv(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	lambda.Start(publisher.PostConfirmation)
}
