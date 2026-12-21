# DangUBI Event

Cognito 가입 완료와 고객 차량 등록 요청은 `user-events.fifo`에 보낸다. 차량 정보 보완은 기존 DynamoDB 차량 연결 항목을 업데이트한다.

| 진입점 | 계약 |
| --- | --- |
| `cmd/post-confirmation` | `PostConfirmation_ConfirmSignUp`에서 `request.userAttributes.sub`를 읽어 `USER_CREATED`를 발행한다. 성공 시 전체 Cognito 이벤트를 그대로 반환한다. 비밀번호 재설정과 기타 트리거도 이벤트를 그대로 반환하며 큐로 보내지 않는다. |
| `cmd/vehicle-registration` | HTTP API payload 2.0의 `POST /me/vehicles`와 `PATCH /me/vehicles/{publicId}`를 처리한다. POST는 SQS에 차량 등록을 접수하고, PATCH는 기존 차량 연결 항목의 누락된 정보를 보완한다. 두 경로 모두 JWT authorizer의 `claims.sub`를 사용한다. |

공통 이벤트 처리, FIFO 발행과 테스트는 `internal/event`에 있다.

## 차량 등록

JWT access token과 `Idempotency-Key` 헤더가 필요하다. 키는 공백과 쉼표를 제외한 출력 가능 ASCII **1~128자**다. 새 등록에는 새 키를 보내고, 응답 유실이나 `503 QUEUE_UNAVAILABLE` 뒤 재시도에는 같은 키와 본문을 보낸다. `sub`가 없거나 Cognito UUID 형식과 다르면 `401 UNAUTHORIZED`, 키가 없거나 잘못됐으면 `400 INVALID_IDEMPOTENCY_KEY`다.

`POST /me/vehicles`의 JSON 본문에 차종과 차량번호를 문자열로 보낸다.

```json
{"vehicleModel":"아반떼","plateNumber":"12가3456"}
```

두 값은 필수이며 앞뒤 공백은 제거한다. 차량번호의 한글과 앞자리 0은 유지한다. 본문이 잘못됐거나 필드가 누락됐거나 공백 제거 후 비어 있으면 `400 INVALID_BODY`를 반환한다. JSON 이스케이프와 기존 필드를 포함한 Sync의 `VEHICLE_LINKED` outbox JSON이 **1,024자**를 넘으면 `400 VEHICLE_DETAILS_TOO_LARGE`를 반환한다. 두 경우 모두 큐로 보내지 않는다.

`202 Accepted`와 `{"requestId":"…"}`를 받으면 큐 접수가 완료된 것이다. 이후 Sync가 차량을 연결하고 두 값을 DynamoDB에 반영하면, Query의 `GET /me/vehicles` 응답에서 `vehicleModel`과 `plateNumber`로 확인할 수 있다. 반영까지 시간이 걸릴 수 있다.

## 차량 정보 보완

`PATCH /me/vehicles/{publicId}`에 `GET /me/vehicles`에서 받은 `publicId`, Cognito access token, `Content-Type: application/json`을 사용한다. 본문에는 보완할 필드만 한 개 또는 두 개 보낸다.

```json
{"vehicleModel":"GV90","plateNumber":"12가 3456"}
```

- `vehicleModel`은 `쏘나타 디 엣지`, `더 올 뉴 아반떼`, `더 뉴 그랜저`, `더 뉴 싼타페`, `더 올 뉴 투싼`, `팰리세이드`, `베뉴`, `코나`, `2027 캐스퍼`, `아이오닉 6 N`, `아이오닉 5 N`, `GV90`, `G90`, `GV80`, `G80`, `GV70`, `GV60`, `G70` 중 하나다.
- `plateNumber`는 `^[0-9]{2,3}[가-힣] [0-9]{4}$` 형식의 문자열이다. 예시는 `12가 3456`과 `123가 4567`이다.
- 두 필드의 값은 형식 그대로 보낸다. `null`, 빈 문자열, 다른 필드(예: `sub`)를 보내면 `400`이다. 사용자 식별자는 JWT의 `claims.sub`에서 가져온다.

성공 응답은 본문 없는 `204 No Content`다. 이후 `GET /me/vehicles`에서 추가한 필드를 확인할 수 있다. Lambda 오류 응답은 `{"code":"…"}` 형식을 따른다.

- `400 INVALID_BODY`는 JSON 또는 필드 검증에 실패한 경우다.
- `401 UNAUTHORIZED`는 유효한 JWT 사용자 식별자가 없는 경우다.
- `404 VEHICLE_NOT_FOUND`는 해당 차량이 없거나 본인에게 연결되지 않은 경우다.
- `409 VEHICLE_DETAILS_ALREADY_SET`은 요청한 필드 중 하나라도 이미 값이 있는 경우다. 이때 어떤 필드도 갱신하지 않는다.
- `500 INTERNAL_ERROR`는 DynamoDB 오류 등 내부 오류가 발생한 경우다.

기존 DynamoDB `customer_scores_v2` 테이블에서 문자열 키 `pk=USER#<sub>`, `sk=LINK#<publicId>`인 항목을 갱신한다. 속성이 없거나 빈 문자열 또는 DynamoDB `NULL`이면 보완할 수 있다. 단일 조건부 업데이트로 항목 생성과 덮어쓰기를 막는다. 같은 필드에 대한 동시 요청에서는 한 건만 성공하며, `version`, `linkedAt` 등 다른 속성은 그대로 유지한다.

**PostgreSQL 기반으로 DynamoDB를 재구축하면 차량 정보 보완으로 추가된 값이 복원되지 않을 수 있다.** 이 값은 DynamoDB에만 저장된다.

## FIFO 메시지

공통 필드는 `version: 1`, `eventId`, `eventType`, `sub`, `occurredAt`이다. `VEHICLE_LINK_REQUESTED`는 `vehicleModel`과 `plateNumber`를 추가한다. `occurredAt`은 UTC RFC 3339 밀리초이고, 등록의 `requestId`는 메시지의 `eventId`와 같다.

`eventId`는 이벤트 유형, 고객 `sub`, 등록 키에서 만든 UUID v5다. 가입 확인은 빈 등록 키를 사용한다. 동일 이벤트는 같은 ID로 보내고, 고객이나 등록 키가 바뀌면 새 ID를 사용한다. `MessageGroupId`에는 `sub`, `MessageDeduplicationId`에는 `eventId`를 넣는다. SQS 중복 제거 기간 이후 재전송도 Sync의 전역 inbox PK로 중복 처리를 막는다.

## 검증과 배포

```sh
go test -mod=readonly -race -count=1 ./...
go vet -mod=readonly ./...
docker buildx build --platform linux/arm64 --provenance=false --load -t dangubi-event:local .
```

Jenkins PR 빌드는 Go 테스트와 정적 검사, AL2023 ARM64 이미지 빌드를 실행한다. 개발 환경은 Infra에서 `ubi-dev-user-events` ECR을 먼저 만들고, Jenkins main 빌드가 발행한 `reports/image-uri.txt`의 digest URI를 `event_image_uri`로 설정한다. Jenkins의 `aws-ecr-jenkins` 자격 증명에는 Event ECR 발행 권한이 필요하다.

실제 DynamoDB 조건식, 동시 요청, 키·속성 보존을 확인하려면 별도 터미널에서 DynamoDB Local을 실행해 통합 테스트를 호출한다.

```sh
docker run --rm -p 127.0.0.1:8000:8000 amazon/dynamodb-local -jar DynamoDBLocal.jar -inMemory -sharedDb
DYNAMODB_LOCAL_ENDPOINT=http://127.0.0.1:8000 go test -mod=readonly -race -count=1 -run '^TestVehicleDetailsDynamoDBLocal$' ./internal/event
```

두 Lambda는 동일한 이미지 digest를 사용한다. Jenkins는 `/var/task/post-confirmation`과 `/var/task/vehicle-registration`이 빌드 이미지에 포함됐는지 확인한다. 가입과 등록 Lambda는 `USER_EVENTS_QUEUE_URL`을 사용한다. 등록 라우트의 OAuth 요청에는 `customer-vehicles/register` 스코프를 포함해야 한다.

같은 환경에서 본문 없이 요청하는 기존 FE를 계속 사용해야 한다면, Event의 두 필드 필수화 배포를 새 본문을 보내는 FE 전환 시점에 맞춘다. Postman에서는 Sync·Query·Event 배포 후 POST의 `202` 응답과 GET 목록의 두 차량 필드를 확인한다.

### PATCH 라우트 배포 인계

- 기존 차량 등록 Lambda(개발 환경 `ubi-dev-event-vehicle-registration`)를 새 Event ECR digest로 배포한다. 아키텍처는 `arm64`, 이미지 진입점은 `/var/task/vehicle-registration`이다.
- 차량 등록 Lambda에 `CUSTOMER_SCORE_TABLE_NAME`을 추가하고 Query Lambda와 같은 `customer_scores_v2`의 실제 테이블명(개발 환경 `ubi-dev-customer-scores-v2`)을 지정한다. 이 환경변수가 비어 있으면 유효한 PATCH는 `500 INTERNAL_ERROR`를 반환하며 POST는 계속 처리한다.
- 차량 등록 Lambda의 실행 역할에 해당 테이블 ARN의 `dynamodb:UpdateItem`을 허용한다. `dynamodb:ReturnValues`를 제한하는 정책은 조건 실패 응답용 `ALL_OLD`를 허용해야 한다. 별도 `dynamodb:GetItem` 권한은 필요 없다. Infra의 현재 실행 역할은 가입 Lambda와 공유한다. DynamoDB 권한을 차량 등록 Lambda에만 부여하려면 기존 SQS·로그 권한을 갖는 전용 역할에 추가한다. [조건부 쓰기 권한 문서](https://aws.amazon.com/blogs/database/handle-conditional-write-errors-in-high-concurrency-scenarios-with-amazon-dynamodb/)
- 고객 HTTP API의 `PATCH /me/vehicles/{publicId}`를 기존 차량 등록 Lambda로 연결한다. Lambda 프록시 payload 2.0, 기존 Cognito JWT authorizer, 등록 라우트의 스코프 정책을 적용한다. OAuth 스코프는 `customer-vehicles/register`이며 개발 환경의 직접 로그인은 기존 허용 스코프를 따른다. PATCH 경로의 Lambda 호출 권한과 브라우저용 CORS 허용 메서드에 `PATCH`를 추가한다.
