# 변경 이력

## 0.6.0 (2026-12-28)

- 프로젝트 뼈대 : 설정 읽기·검증·재로딩, 도메인 타입, 저장 인터페이스, 의존 규칙 검사
- 항목 저장 (SQLite) : 생성·조회·갱신·연장·삭제·목록·정리, 태그, 서비스별 항목 수 상한, 그룹 커밋
- 항목 API (HTTP) 와 `/healthz`. 인증이 없는 동안에는 루프백 주소로만 기동한다
- `rcnd-go` v0.12.1 : 준비한 쿼리 재사용으로 조회 처리량 개선, 정상 쿼리의 Debug 로그를 끔
- 인증 : API Key 로 Token 발급·폐기, 서비스·admin 권한 확인, Token 저장 (SQLite), 요청 로그. 루프백 주소 제한을 없앰
- 운영 : admin API(재로딩, 정리, App ID 목록, 강제 폐기), 만료 항목·Token 의 주기 정리, TTL 연장(`touch`)
- 안정화 : 지표(`/metrics`), 부하 생성기(`lipot-load`), 장애 테스트, 백업 가이드, 컨테이너 이미지
- HTTP/2 (h2c) : 서비스·admin 포트에서 HTTP/1.1 과 함께 받는다. `lipot-load --http2`
- 읽기 성능 조정값 `store.entry.sqlite.read_conns`, `cache_bytes`. 읽기 커넥션 수의 기본값은 CPU 수와 8 중 큰 값. `lipot-load --sizes`(값 크기 분포), `--hot`(요청 쏠림), 크기 구간별 지연
- 만료 정리 묶음을 500건에서 100건으로 줄이고 묶음 사이에 쉼 (정리 중의 쓰기 지연). 지연 히스토그램에 30ms 구간 추가
- `rcnd-go` v0.12.2 : 로그 파일 분할과 보관 (`log_rotate`, `log_max_files`, `log_max_size`)
- 조회 캐시 (`read_cache`, 기본 끔) : 키 단건 조회를 메모리에 둔다. 지표 `lipot_read_cache_*`, `rcnd-go` 의 `dss.CacheStore` 사용
- 배포 : 배포판 만들기(`make dist VERSION=`), systemd 서비스 파일, 설치·운영 문서, 성능 시험 보고, 캐시 튜닝 가이드, MIT 라이선스, 기여·보안 문서, CI
