package event

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestVehicleDetailsDynamoDBLocal(t *testing.T) {
	endpoint := os.Getenv("DYNAMODB_LOCAL_ENDPOINT")
	if endpoint == "" {
		t.Skip("set DYNAMODB_LOCAL_ENDPOINT to run against DynamoDB Local")
	}
	client := dynamodb.New(dynamodb.Options{
		Region:       "ap-northeast-2",
		BaseEndpoint: aws.String(endpoint),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "local", SecretAccessKey: "local"}, nil
		}),
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	table := aws.String(fmt.Sprintf("vehicle-details-test-%d", time.Now().UnixNano()))
	_, err := client.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: table,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := client.DeleteTable(cleanupCtx, &dynamodb.DeleteTableInput{TableName: table}); err != nil {
			t.Error(err)
		}
	})
	handler := NewVehicleDetailsHandler(client, *table)
	seedLink := func(t *testing.T, sub, publicID string, details map[string]types.AttributeValue) map[string]types.AttributeValue {
		t.Helper()
		item := detailsTestKey(sub, publicID)
		item["publicId"] = &types.AttributeValueMemberS{Value: publicID}
		item["linkedAt"] = &types.AttributeValueMemberS{Value: "2026-12-09T01:00:00.000Z"}
		item["version"] = &types.AttributeValueMemberN{Value: "3"}
		item["extra"] = &types.AttributeValueMemberBOOL{Value: true}
		for name, value := range details {
			item[name] = value
		}
		if _, err := client.PutItem(ctx, &dynamodb.PutItemInput{TableName: table, Item: item}); err != nil {
			t.Fatal(err)
		}
		return item
	}
	assertItem := func(t *testing.T, sub, publicID string, want map[string]types.AttributeValue) {
		t.Helper()
		got, err := client.GetItem(ctx, &dynamodb.GetItemInput{TableName: table, Key: detailsTestKey(sub, publicID), ConsistentRead: aws.Bool(true)})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Item, want) {
			t.Errorf("item = %#v, want %#v", got.Item, want)
		}
	}

	t.Run("both details", func(t *testing.T) {
		want := seedLink(t, subA, "both", nil)
		assertDetailsResponse(t, handler, detailsRequest(subA, "both", `{"vehicleModel":"더 올 뉴 아반떼","plateNumber":"012가 0345"}`), http.StatusNoContent, "")
		want["vehicleModel"] = &types.AttributeValueMemberS{Value: "더 올 뉴 아반떼"}
		want["plateNumber"] = &types.AttributeValueMemberS{Value: "012가 0345"}
		assertItem(t, subA, "both", want)
	})

	t.Run("partial update and atomic conflict", func(t *testing.T) {
		want := seedLink(t, subA, "partial", map[string]types.AttributeValue{
			"vehicleModel": &types.AttributeValueMemberS{Value: ""},
			"plateNumber":  &types.AttributeValueMemberNULL{Value: true},
		})
		assertDetailsResponse(t, handler, detailsRequest(subA, "partial", `{"vehicleModel":"쏘나타 디 엣지"}`), http.StatusNoContent, "")
		want["vehicleModel"] = &types.AttributeValueMemberS{Value: "쏘나타 디 엣지"}
		assertItem(t, subA, "partial", want)

		assertDetailsResponse(t, handler, detailsRequest(subA, "partial", `{"vehicleModel":"더 올 뉴 아반떼","plateNumber":"12가 3456"}`), http.StatusConflict, "VEHICLE_DETAILS_ALREADY_SET")
		assertItem(t, subA, "partial", want)

		assertDetailsResponse(t, handler, detailsRequest(subA, "partial", `{"plateNumber":"12가 3456"}`), http.StatusNoContent, "")
		want["plateNumber"] = &types.AttributeValueMemberS{Value: "12가 3456"}
		assertDetailsResponse(t, handler, detailsRequest(subA, "partial", `{"plateNumber":"123가 4567"}`), http.StatusConflict, "VEHICLE_DETAILS_ALREADY_SET")
		assertItem(t, subA, "partial", want)
	})

	t.Run("missing or foreign link", func(t *testing.T) {
		foreign := seedLink(t, subB, "foreign", nil)
		for _, publicID := range []string{"missing", "foreign"} {
			assertDetailsResponse(t, handler, detailsRequest(subA, publicID, `{"vehicleModel":"더 올 뉴 아반떼"}`), http.StatusNotFound, "VEHICLE_NOT_FOUND")
			assertItem(t, subA, publicID, nil)
		}
		assertItem(t, subB, "foreign", foreign)
	})

	t.Run("concurrent writes to the same field", func(t *testing.T) {
		want := seedLink(t, subA, "concurrent", nil)
		type result struct {
			model, body string
			status      int
			err         error
		}
		start := make(chan struct{})
		results := make(chan result, 2)
		for _, model := range []string{"더 올 뉴 아반떼", "GV90"} {
			go func() {
				<-start
				body := fmt.Sprintf(`{"vehicleModel":%q}`, model)
				resp, err := handler.Handle(ctx, detailsRequest(subA, "concurrent", body))
				results <- result{model, resp.Body, resp.StatusCode, err}
			}()
		}
		close(start)
		var winner string
		var conflicts int
		for range 2 {
			got := <-results
			switch {
			case got.err == nil && got.status == http.StatusNoContent && got.body == "":
				winner = got.model
			case got.err == nil && got.status == http.StatusConflict && got.body == `{"code":"VEHICLE_DETAILS_ALREADY_SET"}`:
				conflicts++
			default:
				t.Errorf("unexpected result: %#v", got)
			}
		}
		if winner == "" || conflicts != 1 {
			t.Fatalf("winner = %q, conflicts = %d, want one of each", winner, conflicts)
		}
		want["vehicleModel"] = &types.AttributeValueMemberS{Value: winner}
		assertItem(t, subA, "concurrent", want)
	})
}
