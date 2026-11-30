FROM golang:1.26.11

WORKDIR /workspace

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ENV GOFLAGS=-buildvcs=false
