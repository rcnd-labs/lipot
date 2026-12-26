# lipot

**TTL 을 적용할 수 있는 경량 키-값 저장 서버**

[![CI](https://github.com/rcnd-labs/lipot/actions/workflows/ci.yml/badge.svg)](https://github.com/rcnd-labs/lipot/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/rcnd-labs/lipot)](https://github.com/rcnd-labs/lipot/releases) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[다운로드](https://github.com/rcnd-labs/lipot/releases) · [설치와 운영](docs/operations.md) · [API](#api) · [성능 및 제약사항](#성능-및-제약사항)

> v1.0 이전이다. API 와 설정은 바뀔 수 있다.

## 프로젝트 개요

서비스가 상태나 설정 값을 서버 사이에서 공유할 때, 별도의 RDB 없이 HTTP API 로 저장하고 읽는 서버이다. 실행 파일 하나와 설정 파일 하나로 동작하며, 데이터는 로컬의 SQLite 에 저장한다.

### 특징

- **항목 API** : 생성(키 지정 또는 발급), 조회, 메타 정보 조회, 갱신, TTL 연장, 삭제, 키 접두어·태그 목록
- **수명** : 서비스별 기본·최대 TTL, sliding TTL, 만료 없는 보관, 만료 정리
- **동시 갱신** : 버전을 확인하는 갱신만 받아, 다른 쪽의 변경을 덮어쓰지 않는다
- **인증** : API Key 로 Token 을 발급받아 호출한다. 서비스마다 데이터가 나뉜다
- **운영** : 설정 reload, admin API, `/healthz`, Prometheus 지표, 온라인 백업
- **조회 캐시** (선택) : 자주 읽는 항목을 메모리에 둔다

## 아키텍처

```
서비스 서버들 ── Token 발급, 항목 저장·조회 ──▶ lipot (:8080) ──▶ SQLite (항목, Token)
운영자 ───────── reload, 정리, 지표 ─────────▶ lipot (:8081, 로컬·내부망)
```

## 설치

### 1. 준비

| 항목 | 내용 |
|---|---|
| 서버 | Linux(x86_64 또는 arm64), systemd |
| 최소 사양 | 1 vCPU, 메모리 1GB (GCP `e2-micro` 급) |
| 디스크 | 로컬 디스크. 네트워크 파일시스템에는 두지 않는다 |
| 도구 | `curl`, `openssl`, 예시를 따라 하려면 `jq` |

Go 는 필요하지 않다. 배포판에 실행 파일이 들어 있다. 컨테이너로 쓰려면 [설치와 운영](docs/operations.md#4-컨테이너로-설치) 을 본다.

### 2. 내려받기와 검증

[Releases](https://github.com/rcnd-labs/lipot/releases) 에서 버전을 확인하고 서버의 CPU 에 맞는 압축 파일과 `SHA256SUMS` 를 받는다.

```sh
VERSION=0.6.0
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
BASE=https://github.com/rcnd-labs/lipot/releases/download/v$VERSION

curl -LO $BASE/lipot_${VERSION}_linux_${ARCH}.tar.gz
curl -LO $BASE/SHA256SUMS

sha256sum -c SHA256SUMS --ignore-missing        # "OK" 가 나오면 정상
tar xzf lipot_${VERSION}_linux_${ARCH}.tar.gz
cd lipot_${VERSION}_linux_${ARCH}
bin/lipot --version
```

### 3. 설치

실행 파일, 설정 파일, systemd 서비스 파일을 배치한다.

```sh
sudo useradd --system --home-dir /var/lib/lipot --shell /usr/sbin/nologin lipot
sudo install -m 0755 bin/lipot bin/lipot-load /usr/local/bin/
sudo install -d -m 0750 -o root -g lipot /etc/lipot
sudo install -m 0640 -o root -g lipot packaging/config/app.yaml.example /etc/lipot/app.yaml
sudo install -d -m 0700 -o lipot -g lipot /var/lib/lipot
sudo install -m 0644 packaging/systemd/lipot.service /etc/systemd/system/
```

### 4. Key 설정

admin Key 와 서비스 Key 를 만들어 설정의 자리표시를 바꾼다. **바꾸지 않으면 `<admin-key>` 같은 문자열이 그대로 Key 가 된다.**

```sh
ADMIN_KEY=$(openssl rand -hex 32)
SERVICE_KEY=$(openssl rand -hex 32)
sudo sed -i "s/<admin-key>/$ADMIN_KEY/; s/<service-key>/$SERVICE_KEY/" /etc/lipot/app.yaml
```

서비스 ID(`svc`), 수명, 크기 제한은 `/etc/lipot/app.yaml` 에서 정한다. 모든 항목은 [lipot.example.yaml](lipot.example.yaml) 에 있다.

### 5. 구동

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now lipot

curl -fsS --retry 5 --retry-connrefused --retry-delay 1 http://127.0.0.1:8080/healthz   # {"status":"ok",...}
journalctl -u lipot -n 30                       # 로그 확인
```

설정이 잘못되면 기동하지 않고 원인을 남긴다. 다른 장비의 서버가 접속하게 하려면 TLS 를 처리하는 리버스 프록시 뒤에 둔다. (lipot 은 TLS 를 다루지 않는다)

### 6. 업그레이드

항목 DB 를 [백업](docs/backup.md)한 뒤, 새 배포판의 실행 파일로 바꾸고 `sudo systemctl restart lipot` 한다. 되돌리는 방법은 [설치와 운영](docs/operations.md#7-백업-복원-업그레이드) 에 있다.

## 사용하기

서비스 서버는 서비스 Key 로 Token 을 발급받아 호출한다.

```sh
LIPOT=http://127.0.0.1:8080
# app_id 는 서버마다 다르게, instance_id 는 기동할 때마다 다르게 정한다
TOKEN=$(curl -s -X POST $LIPOT/v1/auth/token -H "X-Api-Key: $SERVICE_KEY" \
  -d '{"app_id":"my-app","instance_id":"run-1"}' | jq -r .token)
AUTH="Authorization: Bearer $TOKEN"
ENTRIES=$LIPOT/v1/services/svc/entries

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

## 성능 및 제약사항

### 성능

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

### 제약사항

- **단일 노드** : 로컬 SQLite 를 사용하므로 같은 DB 를 여러 lipot 이 함께 쓰지 않는다. 여러 노드로 가용성을 확보해야 하는 곳에는 맞지 않는다
- **값은 해석하지 않는 바이트** : 값의 내용 검색과 부분 갱신은 없다
- **암호화 없음** : DB 파일에 값과 Token 이, 설정 파일에 API Key 가 그대로 저장된다
- **TLS 없음** : 다른 장비에서 접속하게 열 때는 TLS 를 처리하는 리버스 프록시 뒤에 둔다

## 문서

| 문서 | 내용 |
|---|---|
| [lipot.example.yaml](./lipot.example.yaml) | 모든 설정 항목 |
| [docs/operations.md](./docs/operations.md) | 설치(systemd, 컨테이너), 운영, 업그레이드, 문제 확인 |
| [docs/backup.md](./docs/backup.md) | 백업과 복원 |
| [docs/cache-tuning.md](./docs/cache-tuning.md) | 조회 캐시 설정·튜닝 가이드 |
| [docs/performance.md](./docs/performance.md) | 성능 시험 보고 |
| [CHANGELOG.md](./CHANGELOG.md) | 변경 이력 |

## 기여와 보안, 라이선스

- 기여 : [CONTRIBUTING.md](CONTRIBUTING.md) 를 참고해 주세요. 이슈와 PR 은 한국어와 영어 모두 괜찮습니다. 모든 참여자는 [행동 강령](CODE_OF_CONDUCT.md)을 따라 주세요.
- 보안 : 취약점은 공개 이슈로 올리지 말고 [SECURITY.md](SECURITY.md) 의 비공개 신고를 이용해 주세요.
- 라이선스 : [MIT](LICENSE)
- 배포판에는 제3자 라이선스 고지(`THIRD_PARTY_NOTICES.txt`)가 함께 들어 있다. 빌드와 개발은 [CONTRIBUTING.md](CONTRIBUTING.md) 를 본다.
