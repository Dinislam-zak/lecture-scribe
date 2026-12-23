FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/worker ./cmd/worker

FROM alpine:3.20
RUN apk add --no-cache ca-certificates ffmpeg font-dejavu
COPY --from=build /out/worker /app/worker
ENV PORT=8080
EXPOSE 8080
CMD ["/app/worker"]