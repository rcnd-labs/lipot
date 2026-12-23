# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 단일 노드와 sqlite 로 동작한다.

개발 중이며 아직 API 가 없다. 현재는 설정을 읽고 검증한 뒤 대기한다.

## 빌드와 실행

```sh
make check   # 빌드, vet, gofmt, 테스트
make run     # config/app.yaml 로 실행
```

설정 항목은 [lipot.example.yaml](./lipot.example.yaml) 을 본다. Key 가 든 설정은 `config/app-local.yaml` 에 두고 `make run ARGS="--configName app-local"` 로 실행한다. (커밋되지 않는다)
