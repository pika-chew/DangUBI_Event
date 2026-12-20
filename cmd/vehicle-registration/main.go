package main

import (
	"context"
	"log"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/pika-chew/DangUBI_Event/internal/event"
)

func main() {
	handler, err := event.NewVehicleHandlerFromEnv(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	lambda.Start(handler.Handle)
}
