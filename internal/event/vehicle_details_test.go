package event

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const testDetailsTable = "customer-scores-v2"

type updateItemStub func(*dynamodb.UpdateItemInput) error

func (stub updateItemStub) UpdateItem(_ context.Context, input *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	return &dynamodb.UpdateItemOutput{}, stub(input)
}

func TestVehicleHandlerRoutesRegistrationAndDetails(t *testing.T) {
	queue := &queueStub{}
	updateCalls := 0
	client := updateItemStub(func(*dynamodb.UpdateItemInput) error {
		updateCalls++
		return nil
	})
	handler := VehicleHandler{
		publisher: NewPublisher(queue, queueURL),
		details:   NewVehicleDetailsHandler(client, ""),
	}

	registered, err := handler.Handle(t.Context(), vehicleRequest(t, subA))
	if err != nil {
		t.Fatal(err)
	}
	id := requestID(t, registered)
	if len(queue.calls) != 1 || updateCalls != 0 {
		t.Fatalf("POST calls: SQS = %d, DynamoDB = %d", len(queue.calls), updateCalls)
	}
	fields := map[string]any{"vehicleModel": "아반떼", "plateNumber": "12가3456"}
	if sent := assertEvent(t, queue.calls[0], "VEHICLE_LINK_REQUESTED", subA, fields); sent != id {
		t.Fatalf("requestId = %q, SQS eventId = %q", id, sent)
	}

	patch := detailsRequest(subA, "vehicle-1", `{"vehicleModel":"쏘나타 디 엣지"}`)
	withoutTable, err := handler.Handle(t.Context(), patch)
	if err != nil || withoutTable.StatusCode != http.StatusInternalServerError || withoutTable.Body != `{"code":"INTERNAL_ERROR"}` {
		t.Fatalf("unconfigured PATCH response = %#v, %v", withoutTable, err)
	}
	if len(queue.calls) != 1 || updateCalls != 0 {
		t.Fatalf("unconfigured PATCH calls: SQS = %d, DynamoDB = %d", len(queue.calls), updateCalls)
	}

	handler.details = NewVehicleDetailsHandler(client, testDetailsTable)
	updated, err := handler.Handle(t.Context(), patch)
	if err != nil || updated.StatusCode != http.StatusNoContent || updated.Body != "" {
		t.Fatalf("PATCH response = %#v, %v", updated, err)
	}
	if len(queue.calls) != 1 || updateCalls != 1 {
		t.Fatalf("PATCH calls: SQS = %d, DynamoDB = %d", len(queue.calls), updateCalls)
	}
}

func TestVehicleDetailsUpdateRequest(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		base64       bool
		model, plate string
	}{
		{"both fields", `{"vehicleModel":"더 올 뉴 아반떼","plateNumber":"012가 0345"}`, false, "더 올 뉴 아반떼", "012가 0345"},
		{"model only", `{"vehicleModel":"쏘나타 디 엣지"}`, false, "쏘나타 디 엣지", ""},
		{"base64 plate only", `{"plateNumber":"12가 3456"}`, true, "", "12가 3456"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := detailsRequest(subA, "vehicle-1", tc.body)
			request.Headers = map[string]string{"x-customer-id": subB}
			request.QueryStringParameters = map[string]string{"sub": subB}
			if tc.base64 {
				request.IsBase64Encoded = true
				request.Body = base64.StdEncoding.EncodeToString([]byte(tc.body))
			}

			var calls int
			client := updateItemStub(func(input *dynamodb.UpdateItemInput) error {
				calls++
				if aws.ToString(input.TableName) != testDetailsTable || !reflect.DeepEqual(input.Key, detailsTestKey(subA, "vehicle-1")) {
					t.Fatalf("wrong table or key: %s, %v", aws.ToString(input.TableName), input.Key)
				}
				if input.ReturnValuesOnConditionCheckFailure != types.ReturnValuesOnConditionCheckFailureAllOld || input.ReturnValues != "" {
					t.Fatalf("unexpected return values configuration: %q, %q", input.ReturnValuesOnConditionCheckFailure, input.ReturnValues)
				}

				names := map[string]string{"#pk": "pk", "#sk": "sk"}
				values := map[string]types.AttributeValue{
					":empty":    &types.AttributeValueMemberS{Value: ""},
					":nullType": &types.AttributeValueMemberS{Value: "NULL"},
				}
				var assignments []string
				condition := "attribute_exists(#pk) AND attribute_exists(#sk)"
				if tc.model != "" {
					names["#vehicleModel"] = "vehicleModel"
					values[":vehicleModel"] = &types.AttributeValueMemberS{Value: tc.model}
					assignments = append(assignments, "#vehicleModel = :vehicleModel")
					condition += " AND (attribute_not_exists(#vehicleModel) OR #vehicleModel = :empty OR attribute_type(#vehicleModel, :nullType))"
				}
				if tc.plate != "" {
					names["#plateNumber"] = "plateNumber"
					values[":plateNumber"] = &types.AttributeValueMemberS{Value: tc.plate}
					assignments = append(assignments, "#plateNumber = :plateNumber")
					condition += " AND (attribute_not_exists(#plateNumber) OR #plateNumber = :empty OR attribute_type(#plateNumber, :nullType))"
				}
				if !reflect.DeepEqual(input.ExpressionAttributeNames, names) || !reflect.DeepEqual(input.ExpressionAttributeValues, values) {
					t.Fatalf("unexpected expression attributes: %v, %v", input.ExpressionAttributeNames, input.ExpressionAttributeValues)
				}
				if aws.ToString(input.ConditionExpression) != condition || aws.ToString(input.UpdateExpression) != "SET "+strings.Join(assignments, ", ") {
					t.Fatalf("unexpected update expressions: %q, %q", aws.ToString(input.ConditionExpression), aws.ToString(input.UpdateExpression))
				}
				return nil
			})
			assertDetailsResponse(t, NewVehicleDetailsHandler(client, testDetailsTable), request, http.StatusNoContent, "")
			if calls != 1 {
				t.Fatalf("UpdateItem calls = %d, want 1", calls)
			}
		})
	}
}

func TestVehicleDetailsRejectsInvalidBody(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"missing", ""},
		{"empty object", `{}`},
		{"null body", `null`},
		{"array", `[]`},
		{"bad JSON", `{"vehicleModel":"쏘나타 디 엣지"`},
		{"trailing JSON", `{"vehicleModel":"쏘나타 디 엣지"}{}`},
		{"null model", `{"vehicleModel":null}`},
		{"numeric plate", `{"plateNumber":1234567}`},
		{"null plate alongside valid model", `{"vehicleModel":"쏘나타 디 엣지","plateNumber":null}`},
		{"legacy model", `{"vehicleModel":"아반떼"}`},
		{"variant", `{"vehicleModel":"GV90 NEOLUN"}`},
		{"unlisted model", `{"vehicleModel":"쏘나타"}`},
		{"blank model", `{"vehicleModel":" "}`},
		{"padded model", `{"vehicleModel":" 더 올 뉴 아반떼"}`},
		{"missing plate space", `{"plateNumber":"12가3456"}`},
		{"extra plate space", `{"plateNumber":"12가  3456"}`},
		{"invalid plate pattern", `{"plateNumber":"1A 3456"}`},
		{"extra plate suffix", `{"plateNumber":"12가 3456\n"}`},
		{"body identity", `{"vehicleModel":"더 올 뉴 아반떼","sub":"` + subB + `"}`},
		{"invalid UTF-8", "{\"vehicleModel\":\"\xff\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := updateItemStub(func(*dynamodb.UpdateItemInput) error {
				t.Fatal("invalid body called UpdateItem")
				return nil
			})
			assertDetailsResponse(t, NewVehicleDetailsHandler(client, testDetailsTable),
				detailsRequest(subA, "vehicle-1", tc.body), http.StatusBadRequest, "INVALID_BODY")
		})
	}
}

func TestVehicleDetailsRequiresJWTIdentity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*events.APIGatewayV2HTTPRequest)
	}{
		{"no authorizer", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer = nil }},
		{"no JWT", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer.JWT = nil }},
		{"no sub", func(r *events.APIGatewayV2HTTPRequest) { delete(r.RequestContext.Authorizer.JWT.Claims, "sub") }},
		{"invalid sub", func(r *events.APIGatewayV2HTTPRequest) { r.RequestContext.Authorizer.JWT.Claims["sub"] = "invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := updateItemStub(func(*dynamodb.UpdateItemInput) error {
				t.Fatal("unauthenticated request called UpdateItem")
				return nil
			})
			request := detailsRequest(subA, "vehicle-1", `{"vehicleModel":"GV90"}`)
			tc.change(&request)
			assertDetailsResponse(t, NewVehicleDetailsHandler(client, testDetailsTable), request, http.StatusUnauthorized, "UNAUTHORIZED")
		})
	}
}

func TestVehicleDetailsMapsUpdateErrors(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		err        error
		status     int
	}{
		{"missing link", "VEHICLE_NOT_FOUND", &types.ConditionalCheckFailedException{}, http.StatusNotFound},
		{"existing link", "VEHICLE_DETAILS_ALREADY_SET", &types.ConditionalCheckFailedException{Item: detailsTestKey(subA, "vehicle-1")}, http.StatusConflict},
		{"service failure", "INTERNAL_ERROR", errors.New("unexpected SDK error containing 12가 3456"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := updateItemStub(func(*dynamodb.UpdateItemInput) error { return fmt.Errorf("UpdateItem: %w", tc.err) })
			request := detailsRequest(subA, "vehicle-1", `{"plateNumber":"12가 3456"}`)
			assertDetailsResponse(t, NewVehicleDetailsHandler(client, testDetailsTable), request, tc.status, tc.code)
		})
	}
}

func detailsRequest(sub, publicID, body string) events.APIGatewayV2HTTPRequest {
	return events.APIGatewayV2HTTPRequest{
		Version:        "2.0",
		RouteKey:       "PATCH /me/vehicles/{publicId}",
		PathParameters: map[string]string{"publicId": publicID},
		Body:           body,
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			Authorizer: &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
				JWT: &events.APIGatewayV2HTTPRequestContextAuthorizerJWTDescription{Claims: map[string]string{"sub": sub}},
			},
		},
	}
}

func detailsTestKey(sub, publicID string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"pk": &types.AttributeValueMemberS{Value: "USER#" + sub},
		"sk": &types.AttributeValueMemberS{Value: "LINK#" + publicID},
	}
}

func assertDetailsResponse(t *testing.T, handler VehicleDetailsHandler, request events.APIGatewayV2HTTPRequest, status int, code string) {
	t.Helper()
	got, err := handler.Handle(t.Context(), request)
	wantBody := ""
	if code != "" {
		wantBody = fmt.Sprintf(`{"code":%q}`, code)
	}
	if err != nil || got.StatusCode != status || got.Body != wantBody {
		t.Fatalf("response = %#v, %v, want status %d and body %q", got, err, status, wantBody)
	}
}
