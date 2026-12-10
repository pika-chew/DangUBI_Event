FROM --platform=$BUILDPLATFORM golang:1.25 AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -mod=readonly -tags lambda.norpc -trimpath -o /out/ ./cmd/...

FROM public.ecr.aws/lambda/provided:al2023
COPY --from=build /out/ /var/task/
ENTRYPOINT ["/var/task/post-confirmation"]
