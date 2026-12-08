# Contexto de compilación: la carpeta services/ (incluye el paquete shared).
#   docker build -f gateway-auth-service/Dockerfile .
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY shared ./shared
COPY gateway-auth-service ./gateway-auth-service
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./gateway-auth-service

# Imagen final mínima, sin shell y con usuario sin privilegios.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/service /service
ENV PORT=8081
EXPOSE 8081
ENTRYPOINT ["/service"]
