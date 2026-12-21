# Imagen para docker compose. En DigitalOcean el frontend se publica como
# sitio estático (ver .do/app.yaml) y no usa esta imagen.
FROM node:22-alpine AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
ARG VITE_LOGO_URL=/logo.png
ARG VITE_APP_NAME="Gestión de Cancelaciones"
ENV VITE_LOGO_URL=$VITE_LOGO_URL VITE_APP_NAME=$VITE_APP_NAME
# Datos del responsable del tratamiento para las páginas legales. Sin ellos la
# página de datos personales avisa que están pendientes de publicar.
ARG VITE_LEGAL_RAZON_SOCIAL=""
ARG VITE_LEGAL_NIT=""
ARG VITE_LEGAL_DOMICILIO=""
ARG VITE_LEGAL_DIRECCION=""
ARG VITE_LEGAL_CORREO=""
ARG VITE_LEGAL_TELEFONO=""
ARG VITE_LEGAL_AREA=""
ARG VITE_LEGAL_VIGENCIA=""
ARG VITE_LEGAL_POLITICA_URL=""
ENV VITE_LEGAL_RAZON_SOCIAL=$VITE_LEGAL_RAZON_SOCIAL VITE_LEGAL_NIT=$VITE_LEGAL_NIT \
    VITE_LEGAL_DOMICILIO=$VITE_LEGAL_DOMICILIO VITE_LEGAL_DIRECCION=$VITE_LEGAL_DIRECCION \
    VITE_LEGAL_CORREO=$VITE_LEGAL_CORREO VITE_LEGAL_TELEFONO=$VITE_LEGAL_TELEFONO \
    VITE_LEGAL_AREA=$VITE_LEGAL_AREA VITE_LEGAL_VIGENCIA=$VITE_LEGAL_VIGENCIA \
    VITE_LEGAL_POLITICA_URL=$VITE_LEGAL_POLITICA_URL
RUN npm run build

FROM nginxinc/nginx-unprivileged:1.27-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
