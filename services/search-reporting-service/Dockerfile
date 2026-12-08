# Contexto de compilación: la carpeta services/ (incluye el paquete shared).
#   docker build -f search-reporting-service/Dockerfile .
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY shared ./shared
COPY search-reporting-service ./search-reporting-service
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./search-reporting-service

# Imagen final mínima, sin shell y con usuario sin privilegios.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/service /service
ENV PORT=8084
EXPOSE 8084
ENTRYPOINT ["/service"]
