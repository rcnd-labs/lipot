# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 단일 노드와 sqlite 로 동작한다.

개발 중이다. 항목 API, Token 인증, `/healthz` 가 동작한다. admin API, 만료 항목 정리, `touch` 는 아직 없다.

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
