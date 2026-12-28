# GCP 성능 측정

자신의 GCP 프로젝트에서 잰다. 만드는 것의 이름은 모두 `lipot-perf` 로 시작한다. **비용이 발생한다.**

```sh
export PROJECT=<GCP 프로젝트 ID>   # 필수
# 지역은 REGION, ZONE 으로 바꾼다 (기본 asia-northeast3, asia-northeast3-a)
```

```sh
perf/vm.sh create     # VM 2대와 서비스 계정 (확인을 받는다)
perf/vm.sh deploy     # 빌드한 실행 파일, 설정, 시험용 Key 복사
perf/vm.sh run        # 10만, 100만 건. 결과는 perf/results/<날짜>/
perf/vm.sh readconns  # 읽기 커넥션 2, 8, 16개 비교 (300만 건, 값 크기 분포)
# 서버 디스크를 바꾸려면: SERVER_DISK_TYPE=pd-ssd SERVER_DISK_SIZE=100GB perf/vm.sh create

perf/run.sh create    # Cloud Run (확인을 받는다). 부하 장비는 위의 VM 을 쓴다
perf/run.sh run

perf/run.sh delete    # 끝나면 반드시 지운다
perf/vm.sh delete
```

- VM 은 8시간 뒤 자동 삭제된다. **Cloud Run 은 지울 때까지 인스턴스 1개의 요금이 나온다.**
- 시험용 Key 와 설정은 `perf/.state/` 에 만들며 커밋하지 않는다.
- 첫 `gcloud compute ssh` 는 로컬에 SSH 키를 만들고 프로젝트 또는 OS Login 에 공개 키를 등록한다.

## 부하

| 이름 | 연결 | 초당 요청 | 조회:갱신:생성 |
|---|---|---|---|
| `target` | 100 | 2,500 | 80:14:6 (조회 2,000, 쓰기 500) |
| `target1000` | 1,000 | 2,500 | 80:14:6 |
| `max` | 100 | 제한 없음 | 70:20:10 |
| `max1000` | 1,000 | 제한 없음 | 70:20:10 |

`vm.sh run` 은 여기에 기동 시간, 메모리, 재로딩 시간, 만료 정리 중의 지연, 로그 파일을 끈 상태의 지연을 더 잰다.

## 로컬에서 설정값 비교

```sh
perf/local.sh setup                 # 빌드, 컨테이너 망과 볼륨, 50만 건 채우기
perf/local.sh run 4 0 --conns 100 --mix 1:0:0 --hot 80:20   # read_conns, cache_bytes
perf/local.sh down                  # 컨테이너, 망, 볼륨 삭제
```

- Docker 가 프로젝트 폴더에 접근할 수 있어야 한다. macOS 의 권한 창을 허용하지 않으면 컨테이너가 시작되지 않고 기다린다.
- Docker Desktop 은 디스크 지연이 거의 없어 디스크가 느릴 때의 비교에는 쓸 수 없다.
- `lipot-load` 의 `--sizes`(값 크기 분포), `--hot`(요청 쏠림)은 부하 장비에서 `measure.sh` 를 실행할 때 `SIZES`, `HOT` 환경변수로 준다.

## Cloud Run 결과를 볼 때

- 데이터가 메모리에 있어 인스턴스가 바뀌면 사라진다. 디스크 쓰기가 없으므로 VM 의 쓰기 수치와 비교하지 않는다.
- 컨테이너까지 h2c 로 배포한다(`USE_HTTP2=true perf/run.sh create`). HTTP/1 컨테이너 포트는 요청 수가 제한된다. ([Cloud Run 할당량](https://docs.cloud.google.com/run/quotas)) 2026-12-24 측정에서 HTTP/1 은 초당 약 640건, h2c 는 2,500건 이상이었다.
- 부하 생성기는 HTTP/1.1 로 준다(기본값). HTTP/2 는 연결 하나에 몰려 초당 800건 안팎에 머물렀다.
- 부하가 크면 `max-instances=1` 이어도 Cloud Run 이 인스턴스를 교체해 데이터와 Token 이 사라진다. 401·404 가 섞인 결과는 쓰지 않는다.

## VM 등급별 성능

```sh
export SERVER_VM=lipot-perf-server-micro LOAD_VM=lipot-perf-load-micro
SERVER_TYPE=e2-micro perf/vm.sh create && perf/vm.sh deploy
python3 perf/tier.py micro      # micro | medium | standard2
python3 perf/sustained.py micro # 10분 지속 부하 확인 (v0.5 성능 기준값)
perf/vm.sh delete
```
