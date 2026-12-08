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
RUN npm run build

FROM nginxinc/nginx-unprivileged:1.27-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /app/dist /usr/share/nginx/html
EXPOSE 8080
