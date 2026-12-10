package main

import (
	"context"
	"log"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/pika-chew/DangUBI_Event/internal/eventruntime"
)

func main() {
	publisher, err := eventruntime.NewPublisher(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	lambda.Start(publisher.PostConfirmation)
}
