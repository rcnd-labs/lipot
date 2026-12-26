# lipot

TTL 을 적용할 수 있는 키-값 저장 서버이다. 서비스가 상태나 설정 값을 서버 사이에서 공유할 때, 별도의 RDB 없이 HTTP API 로 저장하고 읽는다. 실행 파일 하나와 설정 파일 하나로 동작하며 저장에는 SQLite 를 쓴다.

> v1.0 이전이다. API 와 설정은 바뀔 수 있다.

## 기능

- **항목 API** : 생성(키 지정 또는 발급), 조회, 메타 정보 조회, 갱신, TTL 연장, 삭제, 키 접두어·태그 목록
- **수명** : 서비스별 기본·최대 TTL, sliding TTL, 만료 없는 보관, 만료 정리
- **동시 갱신** : 버전을 확인하는 갱신만 받아, 다른 쪽의 변경을 덮어쓰지 않는다
- **인증** : API Key 로 Token 을 발급받아 호출한다. 서비스마다 데이터가 나뉜다
- **운영** : 설정 reload, admin API, `/healthz`, Prometheus 지표, 온라인 백업
- **조회 캐시** (선택) : 자주 읽는 항목을 메모리에 둔다

## 알맞지 않은 경우

- 여러 노드로 나눠 가용성을 확보해야 할 때 (**단일 노드**이다)
- 값의 내용으로 검색하거나 일부만 고쳐야 할 때 (값은 해석하지 않는 바이트이다)
- 저장 데이터를 암호화해야 할 때 (**DB 파일에 값과 Token 이 그대로 저장된다.** 설정 파일의 API Key 도 원문이다)
- lipot 은 TLS 를 다루지 않는다. 다른 장비에서 접속하게 열 때는 TLS 를 처리하는 리버스 프록시 뒤에 둔다

## 빠른 시작

Go 1.27 이상과 `curl`, `jq` 가 필요하다.

```sh
git clone https://github.com/rcnd-labs/lipot.git && cd lipot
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

## API

값은 요청·응답 본문의 바이트이고, 속성은 `X-Entry-*` 헤더로 주고받는다. 서비스 API 는 `Authorization: Bearer <token>` 이 필요하다. `{base}` 는 `/v1/services/{serviceId}/entries` 이다.

| 메서드와 경로 | 기능 |
|---|---|
| `POST /v1/auth/token` | Token 발급 (`X-Api-Key`, 본문 `app_id`, `instance_id`) |
| `DELETE /v1/auth/token` | Token 폐기 |
| `POST {base}` | 키를 발급받아 생성 |
| `PUT {base}/{key}` | `X-Entry-Version` 이 없으면 생성, 있으면 갱신 |
| `GET {base}/{key}` | 값 조회 |
| `GET {base}/{key}/meta` | 메타 정보 조회 |
| `POST {base}/{key}/touch` | TTL 연장 |
| `DELETE {base}/{key}` | 삭제 |
| `GET {base}?prefix=&tag=&limit=&cursor=` | 접두어·태그 목록 (`prefix` 나 `tag` 가 있어야 한다) |
| `GET /healthz` | 상태 확인 (인증 없음) |

| 헤더 | 내용 |
|---|---|
| `X-Entry-Version` | 버전. 갱신할 때 알고 있는 값을 보낸다 |
| `X-Entry-Ttl` | 수명(초). `0` 은 만료 없음(허용한 서비스만) |
| `X-Entry-Tags` | `env=prod,team=billing` |
| `X-Entry-Key`, `X-Entry-Expires-At`, `X-Entry-Checksum` | 응답 : 키, 만료 시각, 값의 CRC32C |

- 오류는 `{"code": "VERSION_CONFLICT", "message": "..."}` 형태의 JSON 이다.
- 키는 영문·숫자·`.`·`_`·`-`·`:`, 256자까지이다. 태그는 항목당 10개까지이다.
- 삭제하거나 만료된 키를 다시 만들면 버전이 1부터 시작한다. 오래 보관한 버전으로 갱신하지 않는다.
- admin API(설정 reload, 정리, Token 관리)는 별도 포트를 쓴다. [설치와 운영](./docs/operations.md#6-운영-작업) 을 본다.
- 서비스 포트와 admin 포트는 HTTP/1.1 과 TLS 없는 HTTP/2(h2c)를 모두 받는다.

## 성능

10분 지속 부하에서 **조회 p99 10ms, 쓰기 p99 30ms** 를 지킨 요청량이다.

| VM (GCP) | CPU, 메모리 | 저장 항목 10만 건 | 저장 항목 100만 건 |
|---|---|---|---|
| `e2-micro` | 공유 2 vCPU (지속 0.25), 1GB | 200건/s | 200건/s |
| `e2-medium` | 공유 2 vCPU (지속 1), 4GB | 500건/s | 500건/s |
| `e2-standard-2` | 2 vCPU, 8GB | 2,000건/s | 1,000건/s |

- "저장 항목"은 시험할 때 미리 저장해 둔 데이터 수이고, `건/s` 는 초당 처리한 요청 수이다.
- 조건 : v0.5, 디스크 `pd-balanced` 50GB, 조회 80%·갱신 14%·생성 6%, 값 1B~32KB 분포, 조회의 80%가 키의 20%에 몰림, 동시 100, 캐시 끔. 조합마다 한 번 잰 값이다.
- 처리량은 장비와 디스크의 영향이 크다. 사용할 환경에서 확인한다.
- 측정 조건과 지연, SQLite·PostgreSQL 비교, 디스크가 병목인 조건은 [성능 시험 보고](./docs/performance.md) 를 본다.

## 조회 캐시

키 단건 조회의 결과를 메모리에 둔다. **기본은 끔**이다.

```yaml
read_cache:
  enabled: true
  ttl: 30m              # 캐시에 두는 최대 시간
  max_bytes: 67108864   # 크기 상한 (64MiB)
```

- **조회가 적은 키에 크게 몰리고 DB 가 메모리보다 클 때** 켠다. 메모리 4GB 서버에 200만 건을 저장한 시험에서, 조회의 95%가 키의 5%에 몰리면 지속 처리량이 1,000에서 1,500건/s 로 늘었고 80%가 20%에 몰리면 늘지 않았다.
- **프로세스 메모리는 `max_bytes` 의 약 2.5배가 더 든다.**
- `ttl` 은 자주 읽는 키가 다시 읽히는 간격보다 훨씬 길게 둔다. 갱신·삭제·만료는 다음 조회에 바로 반영되므로 길게 두어도 옛 값이 나오지 않는다.
- 적중률은 `/metrics` 의 `lipot_read_cache_hits_total`, `lipot_read_cache_misses_total` 로 확인한다.
- lipot 을 거치지 않고 DB 파일을 고치면 캐시에 반영되지 않는다.
- 켤 조건, `ttl`·`max_bytes` 정하는 법, 메모리 어림은 [조회 캐시 설정·튜닝 가이드](./docs/cache-tuning.md) 를 본다.

## 문서

| 문서 | 내용 |
|---|---|
| [lipot.example.yaml](./lipot.example.yaml) | 모든 설정 항목 |
| [docs/operations.md](./docs/operations.md) | 설치(systemd, 컨테이너), 운영, 업그레이드, 문제 확인 |
| [docs/backup.md](./docs/backup.md) | 백업과 복원 |
| [docs/cache-tuning.md](./docs/cache-tuning.md) | 조회 캐시 설정·튜닝 가이드 |
| [docs/performance.md](./docs/performance.md) | 성능 시험 보고 |
| [CHANGELOG.md](./CHANGELOG.md) | 변경 이력 |

## 개발

```sh
make check   # 빌드, vet, gofmt, 테스트
make dist    # linux amd64, arm64 실행 파일
```

부하 생성기 `lipot-load` 가 함께 빌드된다. 시험용 서비스에서 실행한다. 만든 항목은 지우지 않는다.

```sh
LIPOT_LOAD_API_KEY=$API_KEY bin/lipot-load --url http://127.0.0.1:8080 --service svc \
  --keys 100000 --conns 100 --rate 500 --duration 60s --mix 70:20:10
```

## 기여와 보안, 라이선스

- 기여 : [CONTRIBUTING.md](CONTRIBUTING.md) 를 참고해 주세요. 이슈와 PR 은 한국어와 영어 모두 괜찮습니다. 모든 참여자는 [행동 강령](CODE_OF_CONDUCT.md)을 따라 주세요.
- 보안 : 취약점은 공개 이슈로 올리지 말고 [SECURITY.md](SECURITY.md) 의 비공개 신고를 이용해 주세요.
- 라이선스 : [MIT](LICENSE)
