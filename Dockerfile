# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
ARG TARGETOS TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/swt ./cmd/swt

FROM debian:bookworm-slim AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/swt /usr/local/bin/swt
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/swt"]

# Browser starts only to establish or renew an authenticated session.
FROM node:24-bookworm-slim AS login
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates chromium tini \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY poc/login/package*.json ./
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund && npm cache clean --force
COPY poc/login/swt-login.js ./
ENV CHROMIUM_PATH=/usr/bin/chromium HOME=/tmp
USER 10001:10001
ENTRYPOINT ["/usr/bin/tini", "--", "node", "swt-login.js", "--serve"]

FROM python:3.12-slim-bookworm AS wheels
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY local/requirements.txt ./
RUN python -m pip wheel --no-cache-dir --wheel-dir=/wheels -r requirements.txt

FROM python:3.12-slim-bookworm AS local
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libgomp1 \
    && rm -rf /var/lib/apt/lists/*
RUN --mount=from=wheels,source=/wheels,target=/wheels \
    python -m pip install --no-cache-dir --no-index /wheels/*.whl
WORKDIR /app
COPY local/server.py local/models.py ./
ENV HOME=/tmp PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 OPENBLAS_NUM_THREADS=1
USER 10001:10001
ENTRYPOINT ["python", "server.py"]

FROM runtime AS worker
