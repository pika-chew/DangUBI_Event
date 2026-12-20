package event

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-lambda-go/events"
	"github.com/google/uuid"
)

var (
	cognitoSubPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	idempotencyKeyPattern = regexp.MustCompile(`^[[:graph:]]{1,128}$`)
	// The namespace is part of the retry contract. Changing it produces new event IDs.
	eventNamespace = uuid.MustParse("2275b199-3508-4bfc-a29f-b810cca0bfc5")
)

const (
	maxLinkedPayloadChars = 1024
	syncPublicIDLength    = 43
)

type vehicleDetails struct {
	VehicleModel string `json:"vehicleModel,omitempty"`
	PlateNumber  string `json:"plateNumber,omitempty"`
}

type VehicleHandler struct {
	publisher Publisher
	details   VehicleDetailsHandler
}

func (h VehicleHandler) Handle(ctx context.Context, input events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	if input.RouteKey == vehicleDetailsRoute {
		return h.details.Handle(ctx, input)
	}
	return h.publisher.VehicleRegistration(ctx, input), nil
}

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
	if err := p.publish(ctx, message{ID: eventID(userCreated, sub, ""), Type: userCreated, Sub: sub}); err != nil {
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
	details, valid := parseVehicleDetails(input)
	if !valid {
		return errorResponse(http.StatusBadRequest, "INVALID_BODY")
	}
	if !details.fitsLinkedPayload(sub) {
		return errorResponse(http.StatusBadRequest, "VEHICLE_DETAILS_TOO_LARGE")
	}

	id := eventID(vehicleLinkRequested, sub, key)
	if err := p.publish(ctx, message{ID: id, Type: vehicleLinkRequested, Sub: sub, vehicleDetails: details}); err != nil {
		slog.ErrorContext(ctx, "failed to enqueue vehicle registration", "error", err)
		return errorResponse(http.StatusServiceUnavailable, "QUEUE_UNAVAILABLE")
	}
	return response(http.StatusAccepted, fmt.Sprintf(`{"requestId":%q}`, id))
}

func parseVehicleDetails(input events.APIGatewayV2HTTPRequest) (vehicleDetails, bool) {
	body := []byte(input.Body)
	if input.IsBase64Encoded {
		var err error
		body, err = base64.StdEncoding.DecodeString(input.Body)
		if err != nil {
			return vehicleDetails{}, false
		}
	}

	var fields map[string]json.RawMessage
	var details vehicleDetails
	if !utf8.Valid(body) || json.Unmarshal(body, &fields) != nil ||
		json.Unmarshal(fields["vehicleModel"], &details.VehicleModel) != nil ||
		json.Unmarshal(fields["plateNumber"], &details.PlateNumber) != nil {
		return vehicleDetails{}, false
	}

	details.VehicleModel = strings.TrimSpace(details.VehicleModel)
	details.PlateNumber = strings.TrimSpace(details.PlateNumber)
	return details, details.VehicleModel != "" && details.PlateNumber != ""
}

func (details vehicleDetails) fitsLinkedPayload(sub string) bool {
	// Match Sync's initial VEHICLE_LINKED JSON. Its base64url public ID and UTC millisecond timestamp have fixed widths.
	payload, err := json.Marshal(struct {
		Sub      string `json:"sub"`
		PublicID string `json:"publicId"`
		LinkedAt string `json:"linkedAt"`
		Version  int64  `json:"version"`
		vehicleDetails
	}{
		Sub:            sub,
		PublicID:       strings.Repeat("A", syncPublicIDLength),
		LinkedAt:       timestampLayout,
		Version:        1,
		vehicleDetails: details,
	})
	return err == nil && utf8.RuneCount(payload) <= maxLinkedPayloadChars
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
