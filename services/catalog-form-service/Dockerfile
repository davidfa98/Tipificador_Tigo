# Contexto de compilación: la carpeta services/ (incluye el paquete shared).
#   docker build -f catalog-form-service/Dockerfile .
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY shared ./shared
COPY catalog-form-service ./catalog-form-service
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./catalog-form-service

# Imagen final mínima, sin shell y con usuario sin privilegios.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/service /service
ENV PORT=8082
EXPOSE 8082
ENTRYPOINT ["/service"]
