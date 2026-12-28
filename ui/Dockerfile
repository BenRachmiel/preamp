FROM node:22-alpine AS builder
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

# Runs as user 101 on 8080, so it starts under runAsNonRoot.
FROM nginxinc/nginx-unprivileged:alpine
# The entrypoint writes config.js here.
COPY --from=builder --chown=101 /app/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --chmod=755 docker-entrypoint.sh /docker-entrypoint.d/40-preamp-config.sh
EXPOSE 8080
