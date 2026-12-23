# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 단일 노드와 sqlite 로 동작한다.

개발 중이다. 항목 API 와 `/healthz` 가 동작한다. **인증이 아직 없어 루프백 주소(`127.0.0.1`)로만 기동한다.**

## 빌드와 실행

```sh
make check   # 빌드, vet, gofmt, 테스트
make run     # config/app.yaml 로 실행
```

설정 항목은 [lipot.example.yaml](./lipot.example.yaml) 을 본다. Key 가 든 설정은 `config/app-local.yaml` 에 두고 `make run ARGS="--configName app-local"` 로 실행한다. (커밋되지 않는다)

## 호출 예

`config/app-local.yaml` 에 `services` 를 정의한 경우(서비스 ID `svc`)이다.

```sh
curl -i -X PUT http://127.0.0.1:8080/v1/services/svc/entries/config:a -H 'X-Entry-Tags: env=dev' --data-binary 'hello'
curl -i http://127.0.0.1:8080/v1/services/svc/entries/config:a
curl -i -X PUT http://127.0.0.1:8080/v1/services/svc/entries/config:a -H 'X-Entry-Version: 1' --data-binary 'world'
curl -i 'http://127.0.0.1:8080/v1/services/svc/entries?prefix=config:'
curl -i -X DELETE http://127.0.0.1:8080/v1/services/svc/entries/config:a
```
