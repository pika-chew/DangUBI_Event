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
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	vehicleDetailsRoute = "PATCH /me/vehicles/{publicId}"
	vehicleLinkPrefix   = "LINK#"
	maxSortKeyBytes     = 1024
)

var plateNumberPattern = regexp.MustCompile(`^[0-9]{2,3}[가-힣] [0-9]{4}$`)

type vehicleDetailsClient interface {
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
}

type VehicleDetailsHandler struct {
	client    vehicleDetailsClient
	tableName string
}

func NewVehicleDetailsHandler(client vehicleDetailsClient, tableName string) VehicleDetailsHandler {
	return VehicleDetailsHandler{client: client, tableName: tableName}
}

func (h VehicleDetailsHandler) Handle(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	authorizer := request.RequestContext.Authorizer
	if authorizer == nil || authorizer.JWT == nil {
		return errorResponse(http.StatusUnauthorized, "UNAUTHORIZED"), nil
	}
	sub := authorizer.JWT.Claims["sub"]
	if !cognitoSubPattern.MatchString(sub) {
		return errorResponse(http.StatusUnauthorized, "UNAUTHORIZED"), nil
	}

	if request.Version != "2.0" {
		return errorResponse(http.StatusBadRequest, "INVALID_BODY"), nil
	}
	publicID := request.PathParameters["publicId"]
	sortKey := vehicleLinkPrefix + publicID
	if request.RouteKey != vehicleDetailsRoute || strings.TrimSpace(publicID) == "" || len(sortKey) > maxSortKeyBytes {
		return errorResponse(http.StatusNotFound, "VEHICLE_NOT_FOUND"), nil
	}
	details, valid := parseVehicleDetailsPatch(request)
	if !valid {
		return errorResponse(http.StatusBadRequest, "INVALID_BODY"), nil
	}
	if h.tableName == "" {
		slog.ErrorContext(ctx, "CUSTOMER_SCORE_TABLE_NAME is required for vehicle details")
		return errorResponse(http.StatusInternalServerError, "INTERNAL_ERROR"), nil
	}

	err := h.update(ctx, sub, sortKey, details)
	if err == nil {
		return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusNoContent}, nil
	}
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		if len(failed.Item) == 0 {
			return errorResponse(http.StatusNotFound, "VEHICLE_NOT_FOUND"), nil
		}
		return errorResponse(http.StatusConflict, "VEHICLE_DETAILS_ALREADY_SET"), nil
	}

	// SDK errors may include request or item values.
	slog.ErrorContext(ctx, "failed to update vehicle details")
	return errorResponse(http.StatusInternalServerError, "INTERNAL_ERROR"), nil
}

func parseVehicleDetailsPatch(request events.APIGatewayV2HTTPRequest) (map[string]string, bool) {
	body := []byte(request.Body)
	if request.IsBase64Encoded {
		var err error
		body, err = base64.StdEncoding.DecodeString(request.Body)
		if err != nil {
			return nil, false
		}
	}

	var details map[string]string
	if !utf8.Valid(body) || json.Unmarshal(body, &details) != nil || len(details) == 0 {
		return nil, false
	}
	for name, value := range details {
		switch name {
		case "vehicleModel":
			switch value {
			case "쏘나타 디 엣지", "더 올 뉴 아반떼", "더 뉴 그랜저",
				"더 뉴 싼타페", "더 올 뉴 투싼", "팰리세이드", "베뉴", "코나", "2027 캐스퍼",
				"아이오닉 6 N", "아이오닉 5 N",
				"GV90", "G90", "GV80", "G80", "GV70", "GV60", "G70":
			default:
				return nil, false
			}
		case "plateNumber":
			if !plateNumberPattern.MatchString(value) {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return details, true
}

func (h VehicleDetailsHandler) update(ctx context.Context, sub, sortKey string, details map[string]string) error {
	names := map[string]string{"#pk": "pk", "#sk": "sk"}
	values := map[string]types.AttributeValue{
		":empty":    &types.AttributeValueMemberS{Value: ""},
		":nullType": &types.AttributeValueMemberS{Value: "NULL"},
	}
	conditions := []string{"attribute_exists(#pk)", "attribute_exists(#sk)"}
	assignments := make([]string, 0, len(details))
	for _, field := range []string{"vehicleModel", "plateNumber"} {
		value, requested := details[field]
		if !requested {
			continue
		}
		name, placeholder := "#"+field, ":"+field
		names[name] = field
		values[placeholder] = &types.AttributeValueMemberS{Value: value}
		conditions = append(conditions, fmt.Sprintf("(attribute_not_exists(%[1]s) OR %[1]s = :empty OR attribute_type(%[1]s, :nullType))", name))
		assignments = append(assignments, name+" = "+placeholder)
	}

	_, err := h.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(h.tableName),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: "USER#" + sub},
			"sk": &types.AttributeValueMemberS{Value: sortKey},
		},
		ConditionExpression:                 aws.String(strings.Join(conditions, " AND ")),
		UpdateExpression:                    aws.String("SET " + strings.Join(assignments, ", ")),
		ExpressionAttributeNames:            names,
		ExpressionAttributeValues:           values,
		ReturnValuesOnConditionCheckFailure: types.ReturnValuesOnConditionCheckFailureAllOld,
	})
	return err
}
