# lipot

**가벼운 Key-Value 서버 개발 프로젝트**

[![CI](https://github.com/rcnd-labs/lipot/actions/workflows/ci.yml/badge.svg)](https://github.com/rcnd-labs/lipot/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/rcnd-labs/lipot)](https://github.com/rcnd-labs/lipot/releases) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[다운로드](https://github.com/rcnd-labs/lipot/releases) · [설치와 운영](docs/operations.md) · [API](#api-목록) · [성능 및 제약사항](#성능-및-제약사항)

> 현재 v1.0 이전 상태입니다. 개발 중에 API설계와 설정은 일부 변경될 수 있습니다.

## 프로젝트 개요

가벼운 Key-Value 형태의 정보를 저장하기 위한 HTTP API 서버를 개발하는 프로젝트 입니다. 클라우드에 경량 VM 하나로도 운영 가능하도록 별도의 RDB 없이 로컬의 SQLite 를 기본적으로 사용하며, GO 로 개발하여 실행파일 하나로 간편하게 설치할 수 있습니다.

### 특징

- **정보** : 이 서버에 저장되는 정보는 Key-Value 단위로 관리 됨
- **API** : 정보의 생성, 조회, 메타 정보 조회, 갱신, TTL 연장, 삭제, 키 접두어·태그 목록 기능 제공
- **TTL** : 정보의 수명인 TTL은 서비스별로 기본·최대 값을 지정할 수 있고, 무제한 지정, 연장 (sliding TTL) 가능
- **버전** : 정보는 최초 등록부터 갱신 마다, 버전이 변경되며, 조회 및 갱신 시에 버전을 활용하여 동시 접속시 충돌하는 것을 방지함
- **인증** : API Key 로 Token 을 발급받아 호출하는 형태의 인증을 사용하며, API Key는 서비스 단위로 생성하여 사용
- **운영 기능** : 운영 편의를 위해 설정파일 reload, admin API, `/healthz`, Prometheus 지표, 온라인 백업 기능 제공
- **READ CACHE** (선택) : 자주 변경되지 않고, 읽기 위주로 사용하는 경우 메모리에 READ CACHE 를 켜서 사용 가능

## 아키텍처

![lipot 구성도 : 서비스 서버는 서비스 API(:8080), 운영자는 admin API(:8081)를 호출하고, lipot 은 항목과 Token 을 SQLite 에 저장한다](docs/assets/architecture.svg)

- 서비스 서버는 API Key 로 Token 을 발급받아 **서비스 포트**(`:8080`)로 항목을 저장하고 조회한다.
- 운영 작업은 **admin 포트**(`:8081`)로 한다. 로컬이나 내부망에만 연다.

## 설치

### 1. 준비

| 항목    | 내용                                                                                             |
| ----- | ---------------------------------------------------------------------------------------------- |
| 서버    | Linux(x86_64 또는 arm64)                                                                         |
| 최소 사양 | 1 vCPU, 메모리 1GB (GCP `e2-micro` 급)                                                             |
| 디스크   | 로컬 디스크. (네트워크 파일시스템은 권장하지 않음)                                                                  |
| 추가 도구 | `systemd` : 데몬으로 구동하기 위해.<br>`curl`, `openssl` : 제공되는 스크립트 구동을 위해 <br>`jq` : 문서의 예시를 따라 하려면 필요 |

GO 로 개발되었지만, 배포판에 플랫폼 별 바이너리가 포함되어 있으므로, Go 개발 환경 없이 설치가 가능합니다. 컨테이너 형태로 설치하는 것은 [설치와 운영](docs/operations.md#4-컨테이너로-설치) 문서를 참고해 주세요.

### 2. 다운로드와 검증

[Releases](https://github.com/rcnd-labs/lipot/releases) 에서 버전을 확인하고 서버의 CPU 에 맞는 압축 파일과 `SHA256SUMS` 를 다운로드 받아 주세요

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

실행 파일, 설정 파일, systemd 서비스 파일을 설치합니다.

```sh
sudo useradd --system --home-dir /var/lib/lipot --shell /usr/sbin/nologin lipot
sudo install -m 0755 bin/lipot bin/lipot-load /usr/local/bin/
sudo install -d -m 0750 -o root -g lipot /etc/lipot
sudo install -m 0640 -o root -g lipot packaging/config/app.yaml.example /etc/lipot/app.yaml
sudo install -d -m 0700 -o lipot -g lipot /var/lib/lipot
sudo install -m 0644 packaging/systemd/lipot.service /etc/systemd/system/
```

### 4. 보안 Key 설정

openssl 을 통해 임의의 `Admin Key` 와 `Service Key` 를 만들어 app.yaml 파일에 넣어 줍니다. **바꾸지 않으면 `<admin-key>` 같은 문자열이 그대로 Key 가 되므로 주의해주세요**

```sh
ADMIN_KEY=$(openssl rand -hex 32)
SERVICE_KEY=$(openssl rand -hex 32)
sudo sed -i "s/<admin-key>/$ADMIN_KEY/; s/<service-key>/$SERVICE_KEY/" /etc/lipot/app.yaml
```

참고로 서비스 ID(`svc`), TTL, 최대 크기 제한과 같은 각 서비스 설정은 `/etc/lipot/app.yaml` 에 있습니다. 설정 가능한 모든 항목은 [lipot.example.yaml](lipot.example.yaml) 을 참고해 주세요.

### 5. 서버 구동

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now lipot

curl -fsS --retry 5 --retry-connrefused --retry-delay 1 http://127.0.0.1:8080/healthz   # {"status":"ok",...}
journalctl -u lipot -n 30                       # 로그 확인
```

설정이 잘못되면 기동되지 않고 journal 로그에 원인을 남깁니다. 또한 현재 lipot 서버는 TLS 를 직접 처리하지 않으므로, 다른 서버에서 TLS 로 접속하도록 하려면 별도의 HTTP 서버를 리버스 프록시 서버로 구성하여 설치 해야 합니다.

### 6. 업그레이드

로컬 DB 를 [백업](docs/backup.md)한 뒤, 새 배포판의 실행 파일로 바꾸고 `sudo systemctl restart lipot` 한다. 되돌리는 방법은 [설치와 운영](docs/operations.md#7-백업-복원-업그레이드) 을 참고해 주세요.

## API 인증

서버 구동 후 API 를 요청하려면 app.yaml 에 설정한 `SERVICE_KEY` 를 가지고 `Token` 을 발급 받아야 합니다

```sh
LIPOT=http://127.0.0.1:8080
# app_id 는 요청하는 서버 마다, instance_id 는 기동할 때마다 다르게 정하는 것을 권장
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

## API 목록

값은 요청·응답 본문의 바이트이고, 속성은 `X-Entry-*` 헤더로 주고받는다. 서비스 API 는 `Authorization: Bearer <token>` 이 필요하다. `{base}` 는 `/v1/services/{serviceId}/entries` 이다.

| 메서드와 경로                                  | 기능                                                 |
| ---------------------------------------- | -------------------------------------------------- |
| `POST /v1/auth/token`                    | Token 발급 (`X-Api-Key`, 본문 `app_id`, `instance_id`) |
| `DELETE /v1/auth/token`                  | Token 폐기                                           |
| `POST {base}`                            | 키를 발급받아 생성                                         |
| `PUT {base}/{key}`                       | `X-Entry-Version` 이 없으면 생성, 있으면 갱신                 |
| `GET {base}/{key}`                       | 값 조회                                               |
| `GET {base}/{key}/meta`                  | 메타 정보 조회                                           |
| `POST {base}/{key}/touch`                | TTL 연장                                             |
| `DELETE {base}/{key}`                    | 삭제                                                 |
| `GET {base}?prefix=&tag=&limit=&cursor=` | 접두어·태그 목록 (`prefix` 나 `tag` 가 있어야 한다)              |
| `GET /healthz`                           | 상태 확인 (인증 없음)                                      |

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

## Read Cache

각 Key 별로 조회 결과를 메모리에 기록하여, 실제 DB 요청 수를 줄여서 성능향상을 기대할 수 있습니다. 이는 OS 나 SQLite 자체 Cache 와는 별도로 서버에서 구현한 Cache 입니다. 읽기보다 쓰기가 더 많거나, Key 가 많이 분산되어서, 항상 새로운 Key 를 조회한다면 성능 향상 보다는 메모리 사용량이 많아지고, 오히려 성능이 나빠질 수 있기 때문에, 이 설정은 기본적으로 **enabled: false** 로 되어 있습니다.

```yaml
read_cache:
  enabled: true
  ttl: 30m              # 캐시 기록을 보관하는 최대 시간
  max_bytes: 67108864   # 캐시 정보 크기 상한 (64MiB)
```

- **적은 수의 Key에 대해 많은 읽기 요청이 발생하는 경우, DB 가 메모리보다 클 때** 켜면 성능 향상을 기대해볼 수 있음. 참고로 메모리 4GB 서버에 200만 건을 저장한 시험에서, 조회의 95%가 키의 5%에 몰리면 지속 처리량이 1,000에서 1,500건/s 로 늘었고 80%가 20%에 몰리면 늘지 않았음.
- **단 read cache 를 사용하는 경우 Go의 Heap 사용 특성에 따라 프로세스 메모리는 `max_bytes` 의 약 2.5배가 더 소비 될 수 있음**
- `ttl` 은 같은 Key 가 다시 조회되는 간격보다 훨씬 길게 두어야 효과가 있음. 갱신·삭제·만료시에 Cache 를 갱신하므로 충분히 길게 설정해도 문제가 되지는 않음
- 캐시 적중률은 `/metrics` 의 `lipot_read_cache_hits_total`, `lipot_read_cache_misses_total` 로 확인
- lipot API 를 거치지 않고 DB 파일의 정보를 직접 수정한다면, 캐시에는 변경사항이 반영되지 않음.
- read cache 사용 조건, `ttl`·`max_bytes` 설정은 [조회 캐시 설정·튜닝 가이드](./docs/cache-tuning.md) 를 참고

## 성능 및 제약사항

### 성능

충분한 CPU, Memory, Disk IOPS 에서는 더 높은 성능이 나오지만, 제약된 리소스 에서 측정한 성능은 다음과 같습니다.
10분 동안 지속적으로 발생시킨 부하에서 **조회 p99 10ms, 쓰기 p99 30ms** 유지한 처리량 입니다.

| VM Type (GCP)   | CPU, 메모리                 | 저장 항목 10만 건 | 저장 항목 100만 건 |
| --------------- | ------------------------ | ----------- | ------------ |
| `e2-micro`      | 공유 2 vCPU (지속 0.25), 1GB | 200건/s      | 200건/s       |
| `e2-medium`     | 공유 2 vCPU (지속 1), 4GB    | 500건/s      | 500건/s       |
| `e2-standard-2` | 2 vCPU, 8GB              | 2,000건/s    | 1,000건/s     |

- "저장 항목"은 시험할 때 미리 저장해 둔 데이터 수이고, `건/s` 는 초당 처리한 요청 수.
- 측정 조건
	- lipot v0.5
	- 디스크 `pd-balanced` 50GB
	- 조회 80%·갱신 14%·생성 6%, 값 1B~32KB 분포, 조회의 80%가 키의 20%에 몰림, 동시 100 요청
	- READ Cache 끔
	- 조합마다 한 번씩 측정한 값
- 처리량은 장비 유형과 디스크 성능의 영향이 크게 작용. 실제 사용할 환경에서 확인하여 성능을 가늠해봐야 함.
- 자세한 측정 조건과 지연에 대한 기록 및, SQLite·PostgreSQL 비교, 디스크가 병목인 조건에 대한 자세한 정보는 [성능 시험 보고](./docs/performance.md) 문서를 참고

### 제약사항

- **단일 노드** : 로컬 SQLite 를 사용하므로 같은 DB 를 여러 lipot 이 함께 사용할 수 없음. 여러 노드를 구성하여 가용성을 확보해야 하는 경우에는 맞지 않음
- **Value 는 단순한 Bytes** : lipot 은 저장되는 Value 의 내용을 분석하지 않고, 부분 갱신 기능을 제공하지 않음. 
- **암호화 없음** : DB 파일에 값과 Token 이, 설정 파일에 API Key 가 암호화 없이 그대로 저장됨
- **TLS 없음** : 다른 장비에서 보안 접속을 하도록 구성하려면, TLS 를 처리하는 리버스 프록시 서버를 구성하고 그 뒤에 두도록 구성 해야 함

## 제공 문서

| 문서                                             | 내용                                  |
| ---------------------------------------------- | ----------------------------------- |
| [lipot.example.yaml](./lipot.example.yaml)     | 모든 설정 항목                            |
| [docs/operations.md](./docs/operations.md)     | 설치(systemd, 컨테이너), 운영, 업그레이드, 문제 확인 |
| [docs/backup.md](./docs/backup.md)             | 백업과 복원                              |
| [docs/cache-tuning.md](./docs/cache-tuning.md) | 조회 캐시 설정·튜닝 가이드                     |
| [docs/performance.md](./docs/performance.md)   | 성능 시험 보고                            |
| [CHANGELOG.md](./CHANGELOG.md)                 | 변경 이력                               |

## 기여와 보안, 라이선스

- 기여 : [CONTRIBUTING.md](CONTRIBUTING.md) 를 참고해 주세요. 이슈와 PR 은 한국어와 영어 모두 괜찮습니다. 그리고 모든 참여자는 [행동 강령](CODE_OF_CONDUCT.md)을 따라 주세요.
- 보안 : 취약점은 공개 이슈로 올리지 말고 [SECURITY.md](SECURITY.md) 의 비공개 신고를 이용해 주세요.
- 라이선스 : [MIT](LICENSE)
- 배포판에는 제3자 라이선스 고지(`THIRD_PARTY_NOTICES.txt`)가 함께 들어 있고, 로컬 빌드 환경 구성과, 기여 개발에 관련해서는 [CONTRIBUTING.md](CONTRIBUTING.md) 문서를 참고해 주세요.
