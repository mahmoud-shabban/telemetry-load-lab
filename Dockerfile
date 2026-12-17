FROM golang:1.27.1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go telemetry.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /telemetry-lab .

FROM scratch AS runtime
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /telemetry-lab /telemetry-lab
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/telemetry-lab"]


FROM runtime AS generator
ENV ROLE=generator

FROM runtime AS gateway
ENV ROLE=gateway

FROM runtime AS worker
ENV ROLE=worker

# Compose and Kubernetes use this shared image with ROLE set at runtime.
FROM runtime AS shared
