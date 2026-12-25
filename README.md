# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 단일 노드와 sqlite 로 동작한다.

개발 중이다. 항목 API(`touch` 포함), Token 인증, admin API, 만료 정리, `/healthz`, `/metrics` 가 동작한다. 성능 목표는 아직 대상 환경에서 확인하지 않았다.

lipot 은 TLS 를 다루지 않는다. 다른 장비에서 접속하게 열 때는 TLS 를 처리하는 리버스 프록시 뒤에 둔다.

## 빌드와 실행

```sh
make check   # 빌드, vet, gofmt, 테스트
make run     # config/app.yaml 로 실행
```

설정 항목은 [lipot.example.yaml](./lipot.example.yaml) 을 본다. Key 가 든 설정은 `config/app-local.yaml` 에 두고 `make run ARGS="--configName app-local"` 로 실행한다. (커밋되지 않는다)

## 호출 예

`config/app-local.yaml` 에 서비스 ID `svc` 와 그 API Key 를 정의한 경우이다. Key 는 `openssl rand -hex 32` 로 만든다.

```sh
# Token 발급 (app_id 는 서버마다 다르게, instance_id 는 기동할 때마다 다르게 정한다)
TOKEN=$(curl -s -X POST http://127.0.0.1:8080/v1/auth/token -H "X-Api-Key: $API_KEY" \
  -d '{"app_id":"my-app","instance_id":"run-1"}' | jq -r .token)
AUTH="Authorization: Bearer $TOKEN"
ENTRIES=http://127.0.0.1:8080/v1/services/svc/entries

curl -i -X PUT $ENTRIES/config:a -H "$AUTH" -H 'X-Entry-Tags: env=dev' --data-binary 'hello'
curl -i $ENTRIES/config:a -H "$AUTH"
curl -i -X PUT $ENTRIES/config:a -H "$AUTH" -H 'X-Entry-Version: 1' --data-binary 'world'
curl -i "$ENTRIES?prefix=config:" -H "$AUTH"
curl -i -X DELETE $ENTRIES/config:a -H "$AUTH"
curl -i -X DELETE http://127.0.0.1:8080/v1/auth/token -H "$AUTH"
```

## 운영

admin API 는 admin 포트에서 admin Key 로 발급한 Token 으로 호출한다.

```sh
ADMIN=http://127.0.0.1:8081
AUTH="Authorization: Bearer $(curl -s -X POST $ADMIN/v1/auth/token -H "X-Api-Key: $ADMIN_KEY" \
  -d '{"app_id":"ops","instance_id":"run-1"}' | jq -r .token)"

curl -s -X POST $ADMIN/v1/admin/reload -H "$AUTH"                       # 설정 파일 다시 읽기
curl -s $ADMIN/v1/admin/services/svc/apps -H "$AUTH"                    # App ID 목록
curl -s -X DELETE $ADMIN/v1/admin/services/svc/apps/my-app/token -H "$AUTH"   # 강제 폐기
curl -s -X POST $ADMIN/v1/admin/purge -H "$AUTH"                        # 만료 정리를 지금 실행
```

- **유출된 API Key 를 막을 때** : Key 문자열만 바꾸면 그 `key_id` 로 발급한 Token 은 만료될 때까지 유효하다. 새 `key_id` 로 등록하고 이전 것을 지우거나 `enabled: false` 로 끈다.
- purge 에 `{"removed_services": true}` 를 주면 설정에서 지운 서비스의 항목을 무제한 항목까지 지운다.

지표는 admin 포트의 `GET /metrics` (Prometheus 형식)에서 읽는다. 인증이 없으므로 admin 포트는 로컬이나 내부망 주소에 둔다.

백업과 복원은 [docs/backup.md](./docs/backup.md) 를 따른다. 실행 중인 DB 파일을 `cp` 로 복사하지 않는다.

## 컨테이너

```sh
docker build -t lipot .
docker run -v /etc/lipot:/etc/lipot:ro -v lipot-data:/var/lib/lipot -p 8080:8080 lipot
```

설정 파일은 `/etc/lipot/app.yaml` 에 둔다. 컨테이너에서는 `server.listen` 을 `":8080"` 으로 하고, DB 와 로그 경로를 `/var/lib/lipot` 아래로 정한다. 실행 계정은 uid 65532 이므로 마운트한 설정 파일을 이 계정이 읽을 수 있어야 한다.

## 부하 시험

```sh
LIPOT_LOAD_API_KEY=... lipot-load --url http://127.0.0.1:8080 --service svc \
  --keys 100000 --conns 100 --rate 500 --duration 60s --mix 70:20:10
```

서비스 포트는 HTTP/1.1 과 TLS 없는 HTTP/2(h2c)를 모두 받는다. `lipot-load` 는 기본이 HTTP/1.1(연결 여러 개)이고 `--http2 true` 이면 HTTP/2 만 쓴다. HTTP/2 는 요청이 적은 수의 연결에 몰려 부하 생성기가 먼저 한계에 닿을 수 있다.

`--rate` 를 0 으로 하면 응답을 받는 대로 보낸다. 시험용 서비스에서 실행한다. 만든 항목은 지우지 않는다.
