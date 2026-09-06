# Multi-stage Dockerfile for GDriveMirror headless testing and asset compilation
FROM golang:1.22-alpine AS tester
WORKDIR /app

RUN apk add --no-cache git gcc musl-dev nodejs npm

COPY go.mod go.sum ./
RUN go mod download

COPY frontend/package*.json ./frontend/
RUN cd frontend && npm ci

COPY . .

# Execute Go unit tests and frontend regression & build checks
RUN go test -v -count=1 ./...
RUN cd frontend && npm run test:regression && npm run build

CMD ["echo", "All tests and builds passed successfully!"]
