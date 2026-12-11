# Images for the hosted bridge (docker-compose.yml): one build, three targets.
#   behalfd      behalfd with the web app embedded; config generated from env
#   facilitator  the gnolang/x402 fork's gnofacilitator, the version bridge/go.mod pins
#   fake-llm     scripts/fake-llm.py, the inference fallback when no LLM is configured

FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# vite writes to ../bridge/internal/web/appdist (web/vite.config.ts).
RUN mkdir -p ../bridge/internal/web/appdist && npm run build

FROM golang:1.26.11-alpine AS go
RUN apk add --no-cache git
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
# bridge/go.mod replaces gno with ../.cache/gno: the checkout `make deps` makes.
# The commit check keeps a moved tag from changing the build.
ARG GNO_TAG=v1.8.0
ARG GNO_COMMIT=fc79041f4cd1a7b3ed4b316dc5ac14162eb78730
RUN git clone -q --depth 1 --branch "$GNO_TAG" https://github.com/gnolang/gno .cache/gno \
	&& test "$(git -C .cache/gno rev-parse HEAD)" = "$GNO_COMMIT"
COPY bridge/go.mod bridge/go.sum bridge/
RUN --mount=type=cache,target=/root/go/pkg/mod cd bridge && go mod download
COPY bridge/ bridge/
COPY --from=web /src/bridge/internal/web/appdist bridge/internal/web/appdist
ARG VERSION=dev
RUN --mount=type=cache,target=/root/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
	cd bridge \
	&& go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/behalfd ./cmd/behalfd \
	&& go build -trimpath -ldflags "-s -w" -o /out/gnofacilitator github.com/gnolang/x402/cmd/gnofacilitator

FROM alpine:3.22 AS facilitator
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 app
COPY --from=go /out/gnofacilitator /usr/local/bin/gnofacilitator
USER app
EXPOSE 8402
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD wget -qO /dev/null http://127.0.0.1:8402/supported || exit 1
ENTRYPOINT ["gnofacilitator"]

FROM python:3.13-alpine AS fake-llm
RUN adduser -D -H -u 10001 app
COPY scripts/fake-llm.py /usr/local/bin/fake-llm.py
USER app
EXPOSE 8091
ENTRYPOINT ["python3", "-I", "/usr/local/bin/fake-llm.py", "0.0.0.0:8091"]

FROM alpine:3.22 AS behalfd
RUN apk add --no-cache ca-certificates jq \
	&& adduser -D -H -u 10001 app \
	&& mkdir -p /data /run/behalf && chown app:app /data /run/behalf && chmod 700 /data /run/behalf
COPY --from=go /out/behalfd /usr/local/bin/behalfd
COPY deploy/entrypoint.sh /usr/local/bin/behalfd-entrypoint
USER app
VOLUME /data
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s --retries=5 CMD wget -qO /dev/null http://127.0.0.1:8090/api/config || exit 1
ENTRYPOINT ["behalfd-entrypoint"]
