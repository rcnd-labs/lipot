# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 단일 노드와 sqlite 로 동작한다.

개발 중이다. 항목 API(`touch` 포함), Token 인증, admin API, 만료 정리, `/healthz` 가 동작한다. 메트릭(`/metrics`)은 아직 없다.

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

