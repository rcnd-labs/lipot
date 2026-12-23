# 빌드: docker build -t lipot .
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -o /out/ ./cmd/...
RUN mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/lipot /out/lipot-load /usr/local/bin/
# 데이터와 로그를 두는 곳. 실행 계정(nonroot)이 쓸 수 있어야 한다.
COPY --from=build --chown=nonroot:nonroot /out/data /var/lib/lipot
WORKDIR /var/lib/lipot
EXPOSE 8080
# 설정은 /etc/lipot/app.yaml 에 둔다. (이미지에 넣지 않는다)
ENTRYPOINT ["/usr/local/bin/lipot", "--configPath", "/etc/lipot"]
