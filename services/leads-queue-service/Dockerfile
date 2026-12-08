# Contexto de compilación: la carpeta services/ (incluye el paquete shared).
#   docker build -f leads-queue-service/Dockerfile .
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY shared ./shared
COPY leads-queue-service ./leads-queue-service
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./leads-queue-service

# Imagen final mínima, sin shell y con usuario sin privilegios.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/service /service
ENV PORT=8083
EXPOSE 8083
ENTRYPOINT ["/service"]
