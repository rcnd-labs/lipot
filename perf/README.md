# GCP 성능 측정

`rcnd-dev-project` 의 `asia-northeast3` 에서 잰다. 만드는 것의 이름은 모두 `lipot-perf` 로 시작한다.

```sh
perf/vm.sh create     # VM 2대와 서비스 계정 (확인을 받는다)
perf/vm.sh deploy     # 빌드한 실행 파일, 설정, 시험용 Key 복사
perf/vm.sh run        # 10만, 100만 건. 결과는 perf/results/<날짜>/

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

## Cloud Run 결과를 볼 때

- 데이터가 메모리에 있어 인스턴스가 바뀌면 사라진다. 디스크 쓰기가 없으므로 VM 의 쓰기 수치와 비교하지 않는다.
- HTTP/1 컨테이너 포트는 인스턴스당 초당 800건으로 제한된다. ([Cloud Run 할당량](https://docs.cloud.google.com/run/quotas)) lipot 은 지금 HTTP/1 만 받으며, 2026-12-24 측정에서는 초당 450~630건에 머물렀다. 서버의 처리 시간은 1ms 안팎이어서 서버 앞의 구간이 상한으로 보인다.
