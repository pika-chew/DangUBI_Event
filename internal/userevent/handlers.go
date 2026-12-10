package userevent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/google/uuid"
)

var (
	cognitoSubPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	idempotencyKeyPattern = regexp.MustCompile(`^[[:graph:]]{1,128}$`)
	// The namespace is part of the retry contract. Changing it produces new event IDs.
	eventNamespace = uuid.MustParse("2275b199-3508-4bfc-a29f-b810cca0bfc5")
)

func (p Publisher) PostConfirmation(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var input struct {
		TriggerSource string `json:"triggerSource"`
		Request       struct {
			UserAttributes map[string]string `json:"userAttributes"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, errors.New("invalid Cognito post-confirmation event")
	}
	if input.TriggerSource != "PostConfirmation_ConfirmSignUp" {
		return raw, nil
	}
	sub := input.Request.UserAttributes["sub"]
	if !cognitoSubPattern.MatchString(sub) {
		return nil, errors.New("Cognito post-confirmation event has no valid sub")
	}
	if err := p.publish(ctx, eventID(userCreated, sub, ""), userCreated, sub); err != nil {
		return nil, err
	}
	return raw, nil
}

func (p Publisher) VehicleRegistration(ctx context.Context, input events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPResponse {
	if input.Version != "2.0" {
		return errorResponse(http.StatusBadRequest, "INVALID_PAYLOAD_VERSION")
	}
	if input.RouteKey != "POST /me/vehicles" {
		return errorResponse(http.StatusNotFound, "ROUTE_NOT_FOUND")
	}
	authorizer := input.RequestContext.Authorizer
	if authorizer == nil || authorizer.JWT == nil {
		return errorResponse(http.StatusUnauthorized, "UNAUTHORIZED")
	}
	sub := authorizer.JWT.Claims["sub"]
	if !cognitoSubPattern.MatchString(sub) {
		return errorResponse(http.StatusUnauthorized, "UNAUTHORIZED")
	}

	key, valid := idempotencyKey(input.Headers)
	if !valid {
		return errorResponse(http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY")
	}
	id := eventID(vehicleLinkRequested, sub, key)
	if err := p.publish(ctx, id, vehicleLinkRequested, sub); err != nil {
		slog.ErrorContext(ctx, "failed to enqueue vehicle registration", "error", err)
		return errorResponse(http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE")
	}
	return response(http.StatusAccepted, fmt.Sprintf(`{"requestId":%q}`, id))
}

func eventID(eventType, sub, key string) string {
	return uuid.NewSHA1(eventNamespace, []byte(eventType+"\x00"+sub+"\x00"+key)).String()
}

func idempotencyKey(headers map[string]string) (string, bool) {
	var key string
	for name, value := range headers {
		if !strings.EqualFold(name, "Idempotency-Key") {
			continue
		}
		// HTTP API combines repeated header values using commas.
		if key != "" || strings.Contains(value, ",") || !idempotencyKeyPattern.MatchString(value) {
			return "", false
		}
		key = value
	}
	return key, key != ""
}

func errorResponse(status int, code string) events.APIGatewayV2HTTPResponse {
	return response(status, fmt.Sprintf(`{"code":%q}`, code))
}

func response(status int, body string) events.APIGatewayV2HTTPResponse {
	return events.APIGatewayV2HTTPResponse{
		StatusCode: status,
		Headers:    map[string]string{"content-type": "application/json"},
		Body:       body,
	}
}
