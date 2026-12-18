package event

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/google/uuid"
)

const (
	queueURL = "https://sqs.ap-northeast-2.amazonaws.com/123456789012/user-events.fifo"
	subA     = "3f1c9a2e-5b7d-4e8f-a1c2-6d9e0f1a2b3c"
	subB     = "eaf1c740-c7b6-4c50-8711-0bcfaed06731"
)

type queueStub struct {
	calls []*sqs.SendMessageInput
	err   error
}

func (q *queueStub) SendMessage(_ context.Context, input *sqs.SendMessageInput, _ ...func(*sqs.Options)) (*sqs.SendMessageOutput, error) {
	q.calls = append(q.calls, input)
	return &sqs.SendMessageOutput{}, q.err
}

func TestPostConfirmation(t *testing.T) {
	queue := &queueStub{}
	p := NewPublisher(queue, queueURL)
	raw := json.RawMessage(`{"triggerSource":"PostConfirmation_ConfirmSignUp","request":{"userAttributes":{"sub":"` + subA + `","email":"customer@example.com"}},"response":{},"futureField":true}`)
	for range 2 {
		got, err := p.PostConfirmation(context.Background(), raw)
		if err != nil || string(got) != string(raw) {
			t.Fatalf("PostConfirmation() = %s, %v", got, err)
		}
	}
	if len(queue.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(queue.calls))
	}
	first := assertEvent(t, queue.calls[0], "USER_CREATED", subA, nil)
	if second := assertEvent(t, queue.calls[1], "USER_CREATED", subA, nil); first != second {
		t.Fatalf("retry ID = %q, want %q", second, first)
	}
}

func TestPostConfirmationSkipsOtherTriggers(t *testing.T) {
	for _, source := range []string{"PostConfirmation_ConfirmForgotPassword", "PostConfirmation_Unknown"} {
		t.Run(source, func(t *testing.T) {
			queue := &queueStub{}
			p := NewPublisher(queue, queueURL)
			raw := json.RawMessage(`{"triggerSource":"` + source + `","request":{},"response":{}}`)
			got, err := p.PostConfirmation(context.Background(), raw)
			if err != nil || string(got) != string(raw) || len(queue.calls) != 0 {
				t.Fatalf("response = %s, %v, SQS calls = %d", got, err, len(queue.calls))
			}
		})
	}
}

func TestPostConfirmationRejectsMissingSub(t *testing.T) {
	queue := &queueStub{}
	p := NewPublisher(queue, queueURL)
	_, err := p.PostConfirmation(context.Background(), json.RawMessage(`{"triggerSource":"PostConfirmation_ConfirmSignUp","request":{}}`))
	if err == nil || len(queue.calls) != 0 {
		t.Fatalf("error = %v, SQS calls = %d", err, len(queue.calls))
	}
}

func TestVehicleRegistrationUsesJWTSub(t *testing.T) {
	input := vehicleRequest(t, subA)
	input.Body = `{"vehicleModel":"\u3000아반떼 N \t","plateNumber":" 001가3456 ","sub":"` + subB + `","customerId":"` + subB + `","vehicleId":"private-vin"}`
	input.QueryStringParameters = map[string]string{"sub": subB}
	input.PathParameters = map[string]string{"sub": subB}
	input.Headers["x-customer-id"] = subB

	for _, encoding := range []string{"plain", "base64"} {
		t.Run(encoding, func(t *testing.T) {
			request := input
			if encoding == "base64" {
				request.IsBase64Encoded = true
				request.Body = base64.StdEncoding.EncodeToString([]byte(input.Body))
			}
			queue := &queueStub{}
			p := NewPublisher(queue, queueURL)
			got := requestID(t, p.VehicleRegistration(context.Background(), request))
			if len(queue.calls) != 1 {
				t.Fatalf("calls = %d, want 1", len(queue.calls))
			}
			fields := map[string]any{"vehicleModel": "아반떼 N", "plateNumber": "001가3456"}
			if sent := assertEvent(t, queue.calls[0], "VEHICLE_LINK_REQUESTED", subA, fields); got != sent {
				t.Fatalf("requestId = %q, SQS eventId = %q", got, sent)
			}
		})
	}
}

func TestVehicleRegistrationRejectsInvalidBody(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		base64 bool
	}{
		{"empty body", "", false},
		{"malformed JSON", `{"vehicleModel":"아반떼","plateNumber":"12가3456"`, false},
		{"trailing JSON", `{"vehicleModel":"아반떼","plateNumber":"12가3456"}{}`, false},
		{"array", `["아반떼","12가3456"]`, false},
		{"null body", `null`, false},
		{"missing model", `{"plateNumber":"12가3456"}`, false},
		{"missing plate", `{"vehicleModel":"아반떼"}`, false},
		{"incorrect field name", `{"VehicleModel":"아반떼","plateNumber":"12가3456"}`, false},
		{"null model", `{"vehicleModel":null,"plateNumber":"12가3456"}`, false},
		{"numeric plate", `{"vehicleModel":"아반떼","plateNumber":123456}`, false},
		{"object model", `{"vehicleModel":{"name":"아반떼"},"plateNumber":"12가3456"}`, false},
		{"empty model", `{"vehicleModel":"","plateNumber":"12가3456"}`, false},
		{"blank plate", `{"vehicleModel":"아반떼","plateNumber":" \t\u3000"}`, false},
		{"invalid UTF-8", "{\"vehicleModel\":\"\xff\",\"plateNumber\":\"12가3456\"}", false},
		{"invalid base64", "not base64!", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := &queueStub{}
			p := NewPublisher(queue, queueURL)
			input := vehicleRequest(t, subA)
			input.Body = tc.body
			input.IsBase64Encoded = tc.base64
			got := p.VehicleRegistration(context.Background(), input)
			if got.StatusCode != http.StatusBadRequest || got.Body != `{"code":"INVALID_BODY"}` || len(queue.calls) != 0 {
				t.Fatalf("response = %#v, SQS calls = %d", got, len(queue.calls))
			}
		})
	}
}

func TestVehicleRegistrationChecksSerializedOutboxLimit(t *testing.T) {
	// Sync's initial payload with an empty model slot and a real-width public ID.
	outbox := `{"sub":"` + subA + `","publicId":"` + strings.Repeat("A", 43) +
		`","linkedAt":"2026-12-09T01:00:00.000Z","version":1,"vehicleModel":"","plateNumber":"0가"}`
	budget := 1024 - utf8.RuneCountInString(outbox)
	escapedModel := strings.Repeat("<", budget/6) + strings.Repeat("x", budget%6)

	for _, tc := range []struct {
		name     string
		model    string
		plate    string
		accepted bool
	}{
		{"1024 characters with Korean text and outer spaces", " " + strings.Repeat("가", budget) + " ", "0가", true},
		{"1025 characters with Korean text", strings.Repeat("가", budget+1), "0가", false},
		{"1024 characters after JSON escaping", escapedModel, "0가", true},
		{"1025 characters after JSON escaping", escapedModel, "00가", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"vehicleModel": tc.model, "plateNumber": tc.plate})
			if err != nil {
				t.Fatal(err)
			}
			queue := &queueStub{}
			p := NewPublisher(queue, queueURL)
			input := vehicleRequest(t, subA)
			input.Body = string(body)
			got := p.VehicleRegistration(context.Background(), input)
			if tc.accepted {
				requestID(t, got)
				if len(queue.calls) != 1 {
					t.Fatalf("SQS calls = %d, want 1", len(queue.calls))
				}
				return
			}
			if got.StatusCode != http.StatusBadRequest || got.Body != `{"code":"VEHICLE_DETAILS_TOO_LARGE"}` || len(queue.calls) != 0 {
				t.Fatalf("response = %#v, SQS calls = %d", got, len(queue.calls))
			}
		})
	}
}

func TestVehicleRegistrationRejectsMissingIdentityAndInvalidKeys(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*events.APIGatewayV2HTTPRequest)
		status int
	}{
		{"missing sub", func(r *events.APIGatewayV2HTTPRequest) { delete(r.RequestContext.Authorizer.JWT.Claims, "sub") }, http.StatusUnauthorized},
		{"missing authorizer", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer = nil }, http.StatusUnauthorized},
		{"non-JWT authorizer", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer.JWT = nil }, http.StatusUnauthorized},
		{"invalid sub", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer.JWT.Claims["sub"] = "invalid" }, http.StatusUnauthorized},
		{"missing key", func(r *events.APIGatewayV2HTTPRequest) { r.Headers = nil }, http.StatusBadRequest},
		{"combined duplicate headers", func(r *events.APIGatewayV2HTTPRequest) { r.Headers["idempotency-key"] = "one,two" }, http.StatusBadRequest},
		{"duplicate header names", func(r *events.APIGatewayV2HTTPRequest) { r.Headers["Idempotency-Key"] = "duplicate" }, http.StatusBadRequest},
		{"wrong payload version", func(r *events.APIGatewayV2HTTPRequest) { r.Version = "1.0" }, http.StatusBadRequest},
		{"wrong route", func(r *events.APIGatewayV2HTTPRequest) { r.RouteKey = "GET /me/vehicles" }, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := &queueStub{}
			p := NewPublisher(queue, queueURL)
			input := vehicleRequest(t, subA)
			tc.change(&input)
			got := p.VehicleRegistration(context.Background(), input)
			if got.StatusCode != tc.status || len(queue.calls) != 0 {
				t.Fatalf("response = %#v, SQS calls = %d", got, len(queue.calls))
			}
		})
	}
}

func TestVehicleRegistrationScopesIdempotencyToCustomerAndKey(t *testing.T) {
	queue := &queueStub{}
	p := NewPublisher(queue, queueURL)
	ctx := context.Background()
	first := requestID(t, p.VehicleRegistration(ctx, vehicleRequest(t, subA)))
	retry := vehicleRequest(t, subA)
	retry.Headers = map[string]string{"Idempotency-Key": "same-key"}
	second := requestID(t, p.VehicleRegistration(ctx, retry))
	otherCustomer := requestID(t, p.VehicleRegistration(ctx, vehicleRequest(t, subB)))
	newRequest := vehicleRequest(t, subA)
	newRequest.Headers["idempotency-key"] = "another-key"
	otherKey := requestID(t, p.VehicleRegistration(ctx, newRequest))

	if first != second || first == otherCustomer || first == otherKey {
		t.Fatalf("first = %q, retry = %q, other customer = %q, other key = %q", first, second, otherCustomer, otherKey)
	}
	if len(queue.calls) != 4 {
		t.Fatalf("calls = %d, want 4", len(queue.calls))
	}
	for i, want := range []string{first, first, otherCustomer, otherKey} {
		if got := aws.ToString(queue.calls[i].MessageDeduplicationId); got != want {
			t.Errorf("SQS deduplication ID %d = %q, want %q", i, got, want)
		}
	}
}

func TestQueueFailure(t *testing.T) {
	failure := errors.New("SQS test failure")
	queue := &queueStub{err: failure}
	p := NewPublisher(queue, queueURL)
	ctx := context.Background()
	raw := json.RawMessage(`{"triggerSource":"PostConfirmation_ConfirmSignUp","request":{"userAttributes":{"sub":"` + subA + `"}}}`)
	if got, err := p.PostConfirmation(ctx, raw); got != nil || !errors.Is(err, failure) {
		t.Fatalf("PostConfirmation() = %s, %v", got, err)
	}
	input := vehicleRequest(t, subA)
	if got := p.VehicleRegistration(ctx, input); got.StatusCode != http.StatusServiceUnavailable || got.Body != `{"code":"QUEUE_UNAVAILABLE"}` {
		t.Fatalf("VehicleRegistration() = %#v", got)
	}
	if len(queue.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(queue.calls))
	}
	queue.err = nil
	if got, want := requestID(t, p.VehicleRegistration(ctx, input)), aws.ToString(queue.calls[1].MessageDeduplicationId); got != want {
		t.Fatalf("retry requestId = %q, want %q", got, want)
	}
}

func vehicleRequest(t *testing.T, sub string) events.APIGatewayV2HTTPRequest {
	t.Helper()
	var input events.APIGatewayV2HTTPRequest
	raw := `{"version":"2.0","routeKey":"POST /me/vehicles","headers":{"idempotency-key":"same-key"},"requestContext":{"authorizer":{"jwt":{"claims":{"sub":"` + sub + `"}}}}}`
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		t.Fatal(err)
	}
	input.Body = `{"vehicleModel":"아반떼","plateNumber":"12가3456"}`
	return input
}

func requestID(t *testing.T, response events.APIGatewayV2HTTPResponse) string {
	t.Helper()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("response = %#v, want 202", response)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(response.Body), &body); err != nil || len(body) != 1 || body["requestId"] == "" {
		t.Fatalf("invalid response body %q", response.Body)
	}
	return body["requestId"]
}

func assertEvent(t *testing.T, input *sqs.SendMessageInput, eventType, sub string, fields map[string]any) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(aws.ToString(input.MessageBody)), &body); err != nil {
		t.Fatal(err)
	}
	id, _ := body["eventId"].(string)
	if parsed, err := uuid.Parse(id); err != nil || parsed.Version() != 5 || parsed.String() != id {
		t.Fatalf("invalid UUID v5 event ID %q", id)
	}
	ts, _ := body["occurredAt"].(string)
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", ts); err != nil {
		t.Fatalf("invalid UTC millisecond timestamp %q", ts)
	}
	want := map[string]any{"version": float64(1), "eventId": id, "eventType": eventType, "sub": sub, "occurredAt": ts}
	for name, value := range fields {
		want[name] = value
	}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("SQS body = %v, want %v", body, want)
	}
	if aws.ToString(input.QueueUrl) != queueURL || aws.ToString(input.MessageGroupId) != sub || aws.ToString(input.MessageDeduplicationId) != id {
		t.Fatalf("SQS inputs = %#v", input)
	}
	return id
}
