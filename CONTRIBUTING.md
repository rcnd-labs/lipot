# 기여 안내

lipot 에 관심을 가져 주셔서 감사합니다. 버그 신고, 문서 수정, 기능 제안과 코드 기여를 모두 환영합니다. 이슈와 PR 은 한국어와 영어 모두 괜찮습니다.

## 먼저 알아 둘 것

- **보안 취약점은 공개 이슈로 올리지 마세요.** [SECURITY.md](SECURITY.md) 의 비공개 신고를 이용해 주세요.
- 이슈, PR, 토론에서는 [행동 강령](CODE_OF_CONDUCT.md)을 지켜 주세요.
- lipot 은 서비스 시스템이 함께 쓰는 경량 키-값 저장 서버입니다. 값의 해석과 부분 갱신, 값의 내용 검색, 버전 확인 없는 덮어쓰기, 다른 서비스의 데이터 접근, 운영자가 값을 읽는 경로는 의도적으로 만들지 않습니다.
- 범위가 큰 변경(새 기능, 구조 변경, 동작 변경)은 구현하기 전에 [이슈](https://github.com/rcnd-labs/lipot/issues/new)로 먼저 의견을 나눠 주세요. 작은 버그 수정과 문서 수정은 바로 PR 을 올려도 됩니다.

## 개발 환경

Go 1.27 이상이 필요합니다. `rcnd-go` 은 `go.mod` 에 `require`(태그된 버전)로 있으므로 저장소만 clone 하면 바로 빌드됩니다. `Makefile` 이 `GOWORK=off` 로 상위 폴더의 `go.work` 가 있더라도 무시합니다.

```sh
git clone https://github.com/rcnd-labs/lipot.git && cd lipot
make check      # 빌드, vet, gofmt, 테스트(의존 규칙 포함)
make fix-check  # go fix 로 고칠 부분이 있으면 실패한다
```

- go work 를 사용하는 환경이라면 `go.mod` 를 직접 고치는 명령(`go get`, `go mod tidy`)은 `GOWORK=off` 를 붙여 실행해 주세요.
- 현재 `go.mod` 에는 `replace` 를 두지 않습니다. `make check` 의 `no-replace` 검사가 실패시킬 수 있습니다.
- `rcnd-go` 을 함께 고칠 때는 커밋하지 않는 `go.local.mod` 에 `replace` 를 두고 `go build -modfile=go.local.mod ./...` 로 빌드합니다.

### 로컬에서 실행해 보기

```sh
make build

export API_KEY=$(openssl rand -hex 32)
mkdir -p config && cat > config/app-local.yaml <<YAML
app_id: lipot-local
stage: local
server: { listen: "127.0.0.1:8080" }
store:
  entry: { type: sqlite, sqlite: { path: ./data/lipot.db } }
  token: { type: sqlite, sqlite: { path: ./data/lipot-token.db } }
services:
  - id: svc
    api_keys: [ { key_id: svc-1, key: "$API_KEY" } ]
YAML

bin/lipot --configName app-local
```

다른 터미널에서 호출한다. (`API_KEY` 는 위에서 만든 값이다)

```sh
# Token 발급 : app_id 는 서버마다 다르게, instance_id 는 기동할 때마다 다르게 정한다
TOKEN=$(curl -s -X POST http://127.0.0.1:8080/v1/auth/token -H "X-Api-Key: $API_KEY" \
  -d '{"app_id":"my-app","instance_id":"run-1"}' | jq -r .token)
AUTH="Authorization: Bearer $TOKEN"
ENTRIES=http://127.0.0.1:8080/v1/services/svc/entries

curl -i -X PUT $ENTRIES/config:a -H "$AUTH" -H 'X-Entry-Tags: env=dev' --data-binary 'hello'   # 생성
curl -i $ENTRIES/config:a -H "$AUTH"                                                          # 조회
curl -i -X PUT $ENTRIES/config:a -H "$AUTH" -H 'X-Entry-Version: 1' --data-binary 'world'     # 갱신
curl -i "$ENTRIES?prefix=config:" -H "$AUTH"                                                  # 목록
curl -i -X DELETE $ENTRIES/config:a -H "$AUTH"                                                # 삭제
```

### 부하 시험과 배포판

부하 생성기 `lipot-load` 가 함께 빌드된다. 시험용 서비스에서 실행한다. 만든 항목은 지우지 않는다.

```sh
LIPOT_LOAD_API_KEY=$API_KEY bin/lipot-load --url http://127.0.0.1:8080 --service svc \
  --keys 100000 --conns 100 --rate 500 --duration 60s --mix 70:20:10
```

배포판은 커밋하지 않은 변경이 없는 상태에서 `make dist VERSION=<버전>` 으로 만듭니다. `dist/` 에 linux amd64·arm64 압축 파일과 `SHA256SUMS` 가 생깁니다.

## 변경 절차

1. 저장소를 fork 하고 `main` 에서 브랜치를 만듭니다. (예: `fix/만료-판정`, `feature/목록-필터`)
2. 변경하고 `make check`, `make fix-check` 가 통과하는지 확인합니다. 동시 처리에 관한 변경은 `go test -race ./...` 도 실행합니다. PR 을 올리면 같은 검사가 CI 로 돌아갑니다.
3. `main` 을 기준으로 PR 을 올립니다. 한 PR 에는 한 가지 목적만 담아 주세요.
4. 리뷰 의견을 반영한 뒤 병합합니다.

## 코드 규칙

- **패키지 의존 방향을 지킵니다.** `cmd → runner → server → service → repository → base` 순서이며 `internal/archtest` 가 검사합니다. SQL 은 `internal/repository/store/<구현>` 에만 두고, `server` 에는 업무 규칙을 두지 않습니다.
- DB 접근은 `rcnd-go` 의 `dbs` 로 합니다. 설정은 `rcnd-go` 의 `apps` 로 읽으며 설정 파일을 직접 파싱하지 않습니다.
- 저장 구현의 동작이 바뀌면 `internal/repository/store/storetest` 의 공통 테스트를 함께 고칩니다. 모든 구현이 같은 테스트를 통과해야 합니다.
- 로그와 오류 응답에 값, API Key, Token 원문을 넣지 않습니다.
- 동작이 바뀌면 테스트를 추가하거나 고치고, 사용법이나 설정이 바뀌면 [README](README.md), [설정 예시](lipot.example.yaml), [설치와 운영](docs/operations.md), [변경 이력](CHANGELOG.md)도 함께 고쳐 주세요.
- 키, 비밀번호 같은 비밀값을 커밋하지 않습니다. 로컬 설정은 `config/*-local.yaml` 에 둡니다.
- `perf/` 의 GCP 시험은 비용이 발생할 수 있습니다. 참고해 주세요.

## 커밋과 PR 설명

- 커밋 메시지의 첫 줄은 무엇을 바꿨는지 짧게 적습니다. (예: `fix: 만료된 항목이 목록에 보이던 문제를 고친다`)
- PR 설명에는 바꾼 이유와 확인한 방법을 적어 주세요.

## 라이선스

기여한 코드는 이 저장소와 같은 [MIT 라이선스](LICENSE) 로 배포됩니다.
