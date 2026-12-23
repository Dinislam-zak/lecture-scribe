FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN go mod tidy && CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/web ./cmd/web

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /out/web /app/web
ENV PORT=8080
EXPOSE 8080
CMD ["/app/web"]