# DangUBI Event

Cognito 가입 완료와 고객 차량 등록 요청을 `user-events.fifo`에 보낸다. 두 Lambda는 `USER_EVENTS_QUEUE_URL`을 사용한다.

| 진입점 | 계약 |
| --- | --- |
| `cmd/post-confirmation` | `PostConfirmation_ConfirmSignUp`에서 `request.userAttributes.sub`를 읽어 `USER_CREATED`를 발행한다. 성공 시 전체 Cognito 이벤트를 그대로 반환한다. 비밀번호 재설정과 기타 트리거도 이벤트를 그대로 반환하며 큐로 보내지 않는다. |
| `cmd/vehicle-registration` | HTTP API payload 2.0의 `POST /me/vehicles`를 처리한다. JWT authorizer의 `claims.sub`만 사용한다. SQS 접수 후 `202 Accepted`와 `{"requestId":"…"}`를 반환한다. |

공통 이벤트 처리, FIFO 발행과 테스트는 `internal/event`에 있다.

## 차량 등록

JWT access token과 `Idempotency-Key` 헤더가 필요하다. 키는 공백과 쉼표를 제외한 출력 가능 ASCII **1~128자**다. 새 등록에는 새 키를 보내고, 응답 유실이나 `503 QUEUE_UNAVAILABLE` 뒤 재시도에는 같은 키를 보낸다. `sub`가 없거나 Cognito UUID 형식과 다르면 `401 UNAUTHORIZED`, 키가 없거나 잘못됐으면 `400 INVALID_IDEMPOTENCY_KEY`다.

차량 선택과 연결은 Sync가 처리한다. Query는 `USER#<sub>` / `REQUEST#<requestId>`에서 `PENDING`, `PROCESSED`(publicId 필요), `LINK_FAILED`(failureReason 필요)를 읽는다. 현재 Sync는 처리 결과를 PostgreSQL에 기록하며, DynamoDB 항목이 없으면 Query는 `404 REQUEST_NOT_FOUND`를 반환한다. 초기 상태의 작성 주체, 최종 상태의 발행 시점, `PROCESSED`가 이력 준비를 포함하는지는 Sync·Query와 별도 합의가 필요하다.

## FIFO 메시지

본문은 `version: 1`, `eventId`, `eventType`, `sub`, `occurredAt`만 포함한다. `occurredAt`은 UTC RFC 3339 밀리초이고, 등록의 `requestId`는 메시지의 `eventId`와 같다.

`eventId`는 이벤트 유형, 고객 `sub`, 등록 키에서 만든 UUID v5다. 가입 확인은 빈 등록 키를 사용한다. 동일 이벤트는 같은 ID로 보내고, 고객이나 등록 키가 바뀌면 새 ID를 사용한다. `MessageGroupId`에는 `sub`, `MessageDeduplicationId`에는 `eventId`를 넣는다. SQS 중복 제거 기간 이후 재전송도 Sync의 전역 inbox PK로 중복 처리를 막는다.

## 검증과 배포

```sh
go test -mod=readonly -race -count=1 ./...
go vet -mod=readonly ./...
docker buildx build --platform linux/arm64 --provenance=false --load -t dangubi-event:local .
```

Jenkins PR 빌드는 Go 테스트와 정적 검사, AL2023 ARM64 이미지 빌드를 실행한다. 개발 환경은 Infra에서 `ubi-dev-user-events` ECR을 먼저 만들고, Jenkins main 빌드가 발행한 `reports/image-uri.txt`의 digest URI를 `event_image_uri`로 설정한다. Jenkins의 `aws-ecr-jenkins` 자격 증명에는 Event ECR 발행 권한이 필요하다.

두 Lambda는 동일한 digest를 사용한다. Infra가 진입점을 각각 `/var/task/post-confirmation`과 `/var/task/vehicle-registration`으로 설정하고, 등록 라우트에 `customer-vehicles/register` JWT 스코프를 요구한다. 기존 로그인 세션의 토큰으로 등록하려면 웹 클라이언트가 OAuth 요청에 새 스코프를 포함해 토큰을 받아야 한다.
