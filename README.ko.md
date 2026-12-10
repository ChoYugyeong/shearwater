# Shearwater

[English](README.md) · **한국어**

*AI 에이전트가 배포할 수 있는 Docker Compose 서버 — 단, HTTP 증거 없이는 절대 "완료"라고 보고할 수 없어요.*

AI 에이전트가 MCP로 서버를 바꿀 수 있게 됐지만, Docker 소켓이나 플랫폼 API 키를 그대로 넘기면 무엇이 바뀌었고 실제로 잘 뜨는지 알기 어려워요. Shearwater는 에이전트와 Linux 서버 사이에 들어가요. **이미 쓰고 있는 Docker Compose 프로젝트** 앞에 붙이거나(root 불필요, compose 파일은 고치지 않아요), Kubernetes API 일부를 직접 구현한 **자체 런타임**으로 돌릴 수 있어요.

**AI 에이전트(와 운영자)가 얻는 것:**
- **전용 제한 신원과 MCP 설정을 한 번에:** `sw agent add` 한 줄로 네임스페이스 제한 kubeconfig, 에이전트 전용 토큰(관리자 토큰 제외), Claude·Codex·Gemini·Qwen MCP 설정, 운영 스킬, `AGENT.md`를 만들어요(자체 런타임).
- **계획 해시 승인과 정확히 한 번 실행:** 에이전트가 계획을 세우면 사람이 정확한 해시를 승인해요(`sw task approve`). 변경과 적용 기록을 SQLite에 함께 저장해 재시도·모델 교체·서버 재시작에도 두 번 적용하지 않아요.
- **완료 전 HTTP 증거:** 새 사본 하나하나와 Service/호스트 포트가 HTTP 200과 기대한 문구를 돌려주기 전에는 `healthy`가 되지 않아요. 실패하면 `http_failed`와 저장된 증거를 남겨요(`sw task evidence`).
- **에이전트 사이 앱 임대(Lease):** 계획을 저장하면 보유자·의도·만료가 담긴 임대(`shearwater-app-<앱>`)를 잡아요. 다른 에이전트는 중간에 덮어쓰지 못하고 `APP_LEASED retry=safe`를 받아요(`sw lease`).
- **마지막 검증 이미지로 자동 되돌리기:** `--auto-recover`를 켜면 승인된 업데이트의 검증이 확정 실패할 때 마지막으로 HTTP 검증을 통과한 고정 이미지로 한 번 자동으로 돌아가고 다시 검증해요.
- **"리비전 N 이후 바뀐 것과 누가 바꿨는지":** `sw changes --since N`과 MCP `sw_changes`가 바뀐 필드 요약(Secret 값은 숨김), 행위자(사람·에이전트·노드·작업), 접힌 status/하트비트 건수를 돌려줘요(자체 런타임).
- **재시도 여부를 말하는 오류:** `CODE retry=safe|unsafe|never`와 힌트로 에이전트가 다시 시도할지, 먼저 확인할지, 멈출지 바로 판단해요.

[1분 만에 해 보기](#1분-만에-해-보기) · [Docker Compose로 시작하기](#docker-compose로-시작하기) · [자체 런타임으로 시작하기](#자체-런타임으로-시작하기) · [alpha.17에서 새로 생긴 것](#alpha17에서-새로-생긴-것) · [측정 결과](#측정-결과)

<p align="center">
  <img src="docs/media/broken-update-caught.gif" width="576" alt="에이전트의 v2 업데이트가 승인을 기다렸다가 승인 뒤 검증을 통과해요. 다음 이미지는 HTTP 200을 돌려주지만 기대한 문구가 없어서 서버가 healthy 대신 http_failed로 보고하고, 복구는 마지막으로 검증된 이미지로 돌아가요.">
</p>

<details>
<summary>데모 내용을 글로 읽기</summary>

새 GitHub 호스팅 VM에서 [빠른 시작 검사](hack/compose-quickstart-check.py)가 아래 단계를 대본으로 짠 MCP 에이전트와 함께 따라간 기록이에요. 화면의 값은 모두 그 실행의 기록에서 가져왔어요. [워크플로](.github/workflows/compose-quickstart.yml)

1. 에이전트가 `web`을 v2로 업데이트해 달라고 해요. 서버는 계획을 저장하고 `awaiting_approval`을 돌려줘요. 아직 아무것도 안 바뀌어요.
2. 운영자가 `sw task approve`로 그 계획의 해시를 승인해요.
3. 에이전트가 `continue`를 불러요. v2가 적용되고 새 컨테이너가 모두 기대한 문구와 함께 HTTP 200을 돌려줘서 `healthy`예요.
4. 다음 이미지도 같은 방식으로 승인·적용돼요. HTTP 200은 돌려주지만 기대한 문구 대신 점검 페이지가 나와요.
5. 서버는 `healthy`가 아니라 `http_failed`로 보고해요. 에이전트는 이 배포를 완료라고 보고할 수 없어요.
6. `recover`가 마지막으로 통과한 이미지(v2)로 돌아가는 계획을 세워요. 승인 뒤 `healthy`로 검증돼요.

자체 런타임에서 승인 흐름을 재생한 이전 기록은 [에이전트 운영 검증](docs/agent-operations-verification.md)에 있어요.

</details>

## 1분 만에 해 보기

Docker(Engine 또는 Desktop)가 있는 Linux·macOS·WSL에서 돼요(amd64, arm64).

```bash
curl -fsSL https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/install.sh | sh
sw demo
```

`sw demo`는 쓰고 버릴 Compose 앱을 띄우고, 그 앞에 실제 `sw compose serve`를 세운 다음, AI 클라이언트가 받는 것과 같은 MCP 도구로 에이전트 역할을 대본대로 실행해요. 업데이트는 승인을 기다리고, HTTP 200은 돌려주지만 엉뚱한 이미지는 `http_failed`로 보고되고, 복구는 마지막으로 검증된 이미지로 돌아가요. 작은 이미지 세 개를 받은 뒤로는 30초쯤 걸리고, 끝나면 전부 지워요(`--keep`을 주면 켜 둔 채로 내 에이전트를 붙여 볼 수 있어요). 설치 스크립트는 내려받은 파일을 릴리스의 `SHA256SUMS`와 대조하고, 홈 폴더 아래에만 쓰고, `~/.local/bin/sw` 링크를 만들어요.

Docker Desktop(macOS, WSL 통합을 쓰는 Windows)에서는 호스트가 컨테이너 주소에 닿지 못해서 공개한 포트로 검사하고, 맡기는 서비스는 사본이 정확히 하나여야 해요. 이 방식은 Linux에서 시험했고, macOS용 빌드 자체는 아직 Mac에서 돌려 보지 못했어요.

### 다른 방법과 무엇이 다른가요?

- **플랫폼의 MCP 서버(Coolify, Dokploy)**: 에이전트가 팀의 여러 앱에 걸쳐 플랫폼 API를 부를 수 있어요. Shearwater는 에이전트를 기한이 있는 앱 하나로 묶고, 해시로 검토하는 계획에서 멈추고, 결과를 확인한 뒤에야 성공을 보고해요.
- **범용 MCP 승인 프록시**: 도구 호출 전에 사람에게 물어봐요. 그 뒤에 배포가 실제로 됐는지는 몰라요. Shearwater는 새 사본 하나하나를 HTTP로 확인하고 증거를 남겨요.
- **에이전트에게 `docker compose up`을 그냥 맡기기**: 에이전트가 Docker 소켓을 쥐게 되고, 남는 건 "아마 떠 있을 거예요"뿐이에요.

## Docker Compose로 시작하기

Docker와 `docker compose` 플러그인이 있는 Linux 서버(amd64 또는 arm64), 그리고 `docker` 그룹에 속한 운영자 계정이 필요해요. root는 필요 없고, Shearwater는 containerd나 compose 파일을 바꾸지 않아요. 이 단계는 바뀔 때마다 새 GitHub 호스팅 VM에서 공개 릴리스로 그대로 돌려 봐요. alpha.16에서는 위임 뒤 첫 승인 업데이트가 검증되기까지 약 3.5초 걸렸어요(3회 실행). [빠른 시작 검사](.github/workflows/compose-quickstart.yml)

**1. `sw` 설치.** 설치 스크립트가 묶음의 체크섬을 확인하고 이 버전을 홈 폴더 아래에 설치해요.

```bash
curl -fsSL https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/install.sh | sh
```

출력이 `sw 0.1.0-alpha.17`로 끝나면 돼요. `~/.local/bin`이 `PATH`에 없으면 설치 스크립트가 쓸 전체 경로를 알려 줘요. 스크립트를 먼저 읽어 보려면 내려받은 뒤 `sh install.sh`로 실행해요.

**2. Compose 프로젝트 하나 앞에 Shearwater 띄우기.** 계속 켜 두세요.

```bash
sw compose serve --file /srv/shop/compose.yaml --project shop
```

**3. 서비스 하나를 에이전트에게 맡기기.** 이 예시는 `web` 서비스의 업데이트와 복구를 허용하고, 응답에 `Welcome`이 들어 있어야 통과로 봐요. 에이전트는 다른 OS 계정에서 돌리는 걸 권장해서, 넘겨줄 폴더를 홈 밖에 만들어요. `sw task`는 실행 중인 서버를 스스로 찾아요. 서버가 여러 개면 `--listen`을 붙여요.

```bash
sudo install -d -o "$USER" -m 0755 /srv/sw-handoff   # 처음 한 번만
sw task create --name web --port 80 --allow update,recover --expect-body "Welcome" \
  --out /srv/sw-handoff/web --ttl 2h
```

**4. 에이전트 연결.** 에이전트의 MCP 클라이언트에 이 명령을 등록해요. 에이전트는 이 서비스 하나에 묶인 토큰만 받고, Docker 소켓이나 운영자 토큰은 받지 않아요.

```bash
sw mcp --workflow=/srv/sw-handoff/web/work.json --allow-write
```

**5. 제안을 검토하고 승인하기.** 에이전트의 계획이 `awaiting_approval`로 돌아오면 운영자 터미널에서 `sw task approve`를 실행해요. 계획을 보여 주고, `yes`를 입력하면 보여 준 바로 그 해시를 승인해요. 에이전트가 이어서 실행하면 HTTP 증거를 읽을 수 있어요.

```bash
sw task approve
sw task evidence
```

둘 다 마지막에 만든 작업을 써요. 다른 작업은 `--id`로 지정해요. 스크립트에서 쓰거나, 먼저 `sw task review`로 본 계획을 승인할 때는 `--confirm=정확한_계획_해시`를 줘요.

Compose는 업데이트할 때 컨테이너를 새로 만들어서 짧게 끊길 수 있어요. 무중단 롤링이 필요하면 아래 자체 런타임을 쓰세요. compose 파일 여러 개, 에이전트 계정 분리, 실패 처리는 [Compose 안내](docs/compose-backend.md)에 있어요.

## 자체 런타임으로 시작하기

Shearwater에는 서버 한 대나 여러 대(컨트롤 플레인과 워커)에서 도는 작은 런타임도 있어요. Kubernetes API 일부(Pod, Deployment, Service, Secret, RBAC, Ingress, 볼륨, NetworkPolicy)를 직접 구현해서 `kubectl`을 그대로 쓸 수 있고, `k8s.io` 패키지는 하나도 가져오지 않아요. 들어오면 CI가 빌드를 실패시켜요. 롤링 업데이트(아래 측정에서 실패 요청 0건)와 내장 공개 HTTPS 진입점이 더해져요. containerd, runc, 네트워크 도구, 관리자 권한이 필요해요. [설치 준비](docs/install.md)

새 Ubuntu·Debian 서버라면 `sudo python3 install.py --version v0.1.0-alpha.17 --host --apply`가 containerd·runc가 없을 때 설치하고 systemd 서비스를 시작해요. 그다음 `sw setup`으로 인증 정보를 준비하고 첫 앱 안내를 따라가세요. [인증 정보 준비](docs/onboarding.md) · [첫 웹 앱 실행](docs/first-try.md)

**v0.1.0-alpha.17 내려받기** · [install.sh](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/install.sh) · [install.py](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/install.py) · Linux [amd64](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/shearwater-v0.1.0-alpha.17-linux-amd64.tar.gz) / [arm64](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/shearwater-v0.1.0-alpha.17-linux-arm64.tar.gz) · macOS 클라이언트 [arm64](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/shearwater-v0.1.0-alpha.17-darwin-arm64.tar.gz) / [amd64](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/shearwater-v0.1.0-alpha.17-darwin-amd64.tar.gz) · [SHA256SUMS](https://github.com/ChoYugyeong/shearwater/releases/download/v0.1.0-alpha.17/SHA256SUMS)

소스에서 빌드하려면 저장소 루트에서 `. hack/env.sh` 뒤에 `bash hack/build.sh`를 실행해요. [빌드 안내](docs/quickstart.md)

## 앱 하나를 AI에게 맡기기

1. **앱과 권한을 정해요.** 운영자가 `sw task create`로 앱 하나, 허용할 동작, 만료 시간을 정해요. AI에는 그 작업의 `work.json`을 연결해요. 외부 AI의 MCP나 내장 Qwen 대화를 쓸 수 있어요.
2. **정확한 계획을 승인해요.** 운영자 터미널의 `sw task review`에서 대상, 변경 전후 이미지, 검사 조건을 읽어요. `sw task approve`에 그 계획의 해시를 지정해야 AI가 적용할 수 있어요.
3. **결과를 확인하고 이어가요.** 서버는 앱 변경과 적용 기록을 SQLite에 함께 저장해요. 모델이 바뀌거나 서버가 재시작돼도 `continue`는 같은 변경을 한 번만 적용해요. 새 Pod 각각과 내부 Service가 HTTP 200 및 지정한 본문 조건을 통과했는지 `sw task evidence`로 확인할 수 있어요.

복구할 때는 이전에 HTTP 검사까지 통과한 이미지로 새 계획을 만들고 다시 승인해요(`--auto-recover`로 자동 복구를 미리 허용할 수도 있어요). [위임·승인·복구 명령 예제](docs/agent-operations.md)

## 측정 결과

같은 Ubuntu 24.04 VM(2 vCPU · 2,560 MiB)에서 같은 nginx 웹 앱을 시험했어요. alpha.12는 앞선 여섯 회의 기준값이에요. alpha.13은 공개 태그에서 새로 빌드한 배포 파일로 다시 쟀어요. alpha.14부터 alpha.17까지는 다시 재지 않았어요.

| 측정 항목 | 공개 alpha.12 | 공개 alpha.13 |
| --- | ---: | ---: |
| 사본 10개 업데이트 중앙값 (6회) | 22.80초 | **2.83초** |
| 업데이트 중 오류 / 전체 요청 | 0 / 13,762 | **0 / 1,750** |
| 120 Pod 직접 연결 오류 / 전체 요청 (30초 × 2회) | 27,474 / 72,000 | **0 / 72,000** |
| 120 Pod 직접 연결 오류 / 전체 요청 (별도 90초) | 미측정 | **0 / 108,000** |

업데이트 중에는 초당 100개의 새 연결을 보내고, 사본 열 개와 내부 Service가 모두 새 본문을 반환하면 시간을 멈췄어요. alpha.13의 교체 시간이 이 장비에서 87.6% 줄어 구간 내 요청 수도 줄었어요. 밀도 시험에서는 120개 Pod 각각에 초당 10건을 재시도 없이 직접 보냈어요. 120개는 이 시험에서 가장 높은 단계예요. [회차별 결과와 조건](docs/connection-verification.md) · [측정값 CSV](docs/benchmarks/alpha13.csv) · [실행 파일과 체크섬](https://github.com/ChoYugyeong/shearwater/releases/tag/v0.1.0-alpha.13)

### 실제 리소스 사용량

이전 WSL 2 시험(2026-11-11)에서는 BusyBox Pod 10개를 띄우고 60초 동안 유휴 상태를 관찰했어요. `sw server`의 최대 RSS는 34.76 MB, 디스크 쓰기는 0 B였어요. containerd와 앱이 쓰는 자원은 별도예요. [측정 범위와 재현 방법](docs/stage1-verification.md)

2026-11-17에는 alpha.9를 Docker Compose, K3s와 같은 장비에서 같은 앱으로 돌려 메모리·배포 준비 시간·업데이트 중 오류를 쟀어요. 세 도구는 기능 범위가 달라서 순위로 읽으면 안 돼요. [비교 조건과 결과](docs/benchmarks/runtime-comparison-alpha9.md)

같은 측정을 이제 GitHub Actions에서 minikube까지 넣어 돌려요(수동 실행과 매주 자동 실행). 2026-11-24에는 4코어 공유 러너에서 네 도구를 하나씩 3회 반복으로 쟀어요. [CI 비교와 결과](docs/benchmarks/runtime-bench-ci.md)

## 어떤 환경에 맞나요?

신뢰하는 작은 HTTP 앱을 서버 한 대나 몇 대에서 맡기는 **실험적 알파**예요. IPv4·TCP ClusterIP를 지원해요. 대기 컨트롤 플레인과 증인은 alpha.17부터 있고, 지금까지는 서버 흉내에서만 확인했어요. 선택 기능인 공개 진입점이 주석을 단 Service의 TLS를 맡지만, 공개 도메인 연결과 로그인은 따로 확인해야 하고, 이미지 복구에는 DB 데이터 복원이 포함되지 않아요. `securityContext`는 Pod Security로 검사할 수 있지만 컨테이너는 런타임 기본 보안 설정으로 돌아요. RBAC·쿼터·NetworkPolicy로 사용자를 나누지만, 악의적인 사용자를 막도록 단단히 검증하지는 않았어요. [호환표](docs/compatibility.md)

이미 Docker Compose로 앱 몇 개를 돌리고 있다면 Compose는 그대로 두고 그 앞에 Shearwater를 붙이세요. 검증된 고가용성 컨트롤 플레인, 네트워크 스토리지, Helm, 전체 Kubernetes API가 필요하면 Kubernetes나 K3s를 살펴보세요. [도구별 용도 비교](docs/choosing-shearwater.md)

## 릴리스 기록

### alpha.17에서 새로 생긴 것

- **`sw demo`.** 명령 하나로 쓰고 버릴 Compose 앱과 대본 에이전트를 띄워 전체 흐름을 내 PC에서 보여 줘요. [1분 만에 해 보기](#1분-만에-해-보기)
- **한 줄 설치, arm64, macOS 클라이언트.** `install.sh`가 root 없이 한 사용자용으로 설치해요. 릴리스에 Linux arm64와, 클라이언트 명령(`demo`, `compose serve`, `task`, `mcp`)의 macOS 빌드가 들어가요. 런타임 자체는 계속 Linux 전용이에요.
- **짧아진 운영자 명령.** `sw task`가 실행 중인 `sw compose serve`를 찾아서 `--config-dir`·`--listen`·`-n`이 필요 없고, `--id`를 빼면 마지막에 만든 작업을 써요. `sw task approve`는 터미널에서 계획을 보여 주고 `yes`를 입력하면 보여 준 바로 그 해시를 승인해요. 터미널이 아니면 여전히 `--confirm`이 필요해요.
- **Docker Desktop.** Docker가 컨테이너를 가상 머신 안에 두는 환경에서는 `sw compose serve`가 서비스를 공개한 포트로 검사해요(`--replica-checks`, 서비스당 사본 하나).
- **에이전트 신원 한 번에 만들기 (`sw agent`).** `sw agent add NAME --namespace NS [--client claude|codex|gemini|qwen|all]`로 네임스페이스 제한 kubeconfig, 에이전트 전용 `sw/` 연결 폴더(`admin.token` 제외), MCP 설정, 내장 `skills/shearwater-ops/` 사본, `AGENT.md`를 한 번에 만들고 클라이언트 연결 명령을 출력해요. 네임스페이스 제한 토큰으로 조회·진단·변경 요약·단일 네임스페이스 검증/적용 MCP 도구가 관리자 토큰 폴백 없이 동작해요. [에이전트 신원 안내](docs/agent-identity.md)
- **리비전 N 이후 변경과 행위자 (`sw changes`, MCP `sw_changes`).** API·노드·작업 쓰기마다 같은 트랜잭션에 행위자(`admin`, 사용자·에이전트 이름, `system:node:NAME`, `task:ID`)와 경로(`kubectl`, `api`, `node`, `task`)를 남겨요. `sw changes --since N`과 `sw_changes`는 바뀐 필드 요약(Secret 값 제외), 접힌 status/하트비트 건수, 다음 커서(`next`)를 돌려줘요.
- **에이전트 사이 앱 임대 (`sw lease`, `coordination.k8s.io/v1` Lease).** 위임 계획을 저장하면 보유자·의도·만료(최대 15분)가 담긴 `shearwater-app-<앱>` 임대를 잡아요. 다른 작업이 같은 앱을 계획하려 하면 `APP_LEASED retry=safe`와 보유자·만료·의도를 돌려주고, 운영자는 `sw lease list` / `sw lease release`나 `kubectl get leases`로 확인·해제해요. [에이전트 운영 안내](docs/agent-operations.md)
- **검증 실패 시 자동 복구 (`--auto-recover`).** `sw task create ... --allow update,recover --auto-recover`로 만든 작업은 승인된 업데이트의 첫 확정 검증 실패 시 마지막으로 HTTP 검증을 통과한 고정 이미지로 한 번 자동 복구하고 다시 검증해요. 원래 실패와 복구 결과가 모두 `sw task evidence`에 남아요.
- **두 번째 컨트롤 플레인과 증인.** `sw node token --control-plane` / `--witness`, `sw join --control-plane` / `--witness`, `sw ha status`. 리더는 동기 상태인 대기 서버가 커밋한 뒤에야 쓰기를 커밋하고, 증인(데이터 없음, 한 표, 워커여도 됨)이 대기 서버의 인계를 허락해요. 서버 세 대 흉내에서 쓰기를 계속 넣는 중에 리더를 SIGKILL로 죽인 QA 한 번에서, 7.4초 뒤 대기 서버가 리더가 됐고 성공 응답을 받은 쓰기 1,868건이 모두 있었고, 앱은 프로브 160번에 모두 답했어요. 서로 다른 실제 서버에서는 아직 확인하지 않았어요. [컨트롤 플레인 두 대 안내](docs/ha.md)
- **작은 수정.** 하위 명령의 `--help`, 공개 진입점 주소와 ACME 설정을 저장하기 전에 검사, 설치 도우미와 인증서 갱신 보정, 컨테이너를 아직 시작하지 못한 Pod의 진단 문구.

에이전트 기능은 QA 서버에서 처음부터 끝까지, 대기 컨트롤 플레인은 서버 세 대 흉내에서 확인했어요. `sw demo`·설치 스크립트·공개 포트 검사 방식은 Linux(amd64)에서 돌려 봤어요. arm64와 macOS 빌드는 교차 빌드한 것이고 그런 기기에서는 아직 돌려 보지 못했어요. [릴리스 기록](docs/releases.md)

### alpha.16에서 새로 생긴 것

- **여러 서버로 써요.** 컨트롤 플레인을 `sw up --advertise-address IP`로 시작하고, `sw node token`이 출력하는 명령을 각 워커에서 실행해요(`sw join`). Pod는 여러 노드에 나뉘어 배치되고(nodeSelector, node affinity, taint, 요청 자원), VXLAN Pod 네트워크로 서로 닿고, 서버가 응답하지 않으면 컨트롤러가 다른 노드에 다시 만들어요. alpha.16에서는 컨트롤 플레인이 한 대예요(고가용성은 아직 없어요). [여러 서버](docs/multi-node.md)
- **여러 사람과 에이전트가 나눠 써요.** RBAC(Role, ClusterRole, 바인딩, `kubectl auth can-i`·`whoami`), 네임스페이스 하나만 다루는 kubeconfig를 만드는 `sw user add NAME --namespace NS`, ResourceQuota와 Pod Security를 지원해요. 쿼터와 Pod Security는 Deployment가 만드는 Pod에도 적용돼요. [접근 제어](docs/access-control.md)
- **클러스터 DNS와 Ingress.** 모든 노드에서 `sw`가 `<service>.<namespace>.svc.cluster.local`에 답해요. Ingress는 공개 진입점에서 호스트와 경로로 연결하고, 호스트는 먼저 차지한 네임스페이스의 것으로 남아요. [DNS](docs/dns.md) · [Ingress](docs/ingress.md)
- **영속 볼륨과 NetworkPolicy.** 기본 `local-path` StorageClass로 PVC를 쓰면 Pod가 데이터가 있는 노드에 배치돼요. NetworkPolicy는 모든 노드에서 적용돼요.

서버 세 대를 흉내 낸 환경(서버마다 별도 network namespace·containerd·cgroup)에서 워커 장애를 포함한 9단계로 확인했어요. 실제로 서로 다른 서버와 클라우드 네트워크에서는 아직 확인하지 않았어요. VXLAN은 암호화하지 않으니 사설망이나 VPN 위에서 써요. [릴리스 기록](docs/releases.md)

### alpha.15에서 추가된 것

- **실패한 검사가 어디서 왜 실패했는지 알려 줘요.** 배포가 HTTP 검사를 통과하지 못하면(`http_failed`) 에이전트는 어느 검사가 몇 개 사본에서 왜 실패했는지 받아요. 예: `HTTP 200, expected text missing`. 기대한 문구 자체는 적지 않아요. `diagnose`도 마지막 실패 검사를 시각과 함께 보여 줘요.
- **증거가 무엇을 보여 줬는지 말해요.** `sw task evidence`가 저장된 증거의 결과(`passed`/`failed`), 확인 시각, 목표 세대를 보여 줘서, 방금 검증된 앱이 미확인처럼 읽히지 않아요.
- **공개 진입점 인증서 갱신이 더 안정적이에요.** 갱신 시기가 되면 바로 깨어나고, 새 인증서가 안전하게 유효해질 때까지 이전 인증서를 계속 써요. `sw edge status`가 만료를 표시하고, 백업에 진입점 설정·ACME 계정 키·인증서가 들어가요.
- **시작·검증 출력이 더 분명해요.** 시작이 실패하면 `sw up`이 서버 로그의 마지막 줄을 보여 주고, verify의 사실 문구가 백엔드마다 실제로 검사한 대상(Pod와 Service, 또는 컨테이너와 호스트 포트)을 적어요.

실패 설명은 새 GitHub 호스팅 VM의 실제 Docker에서 확인해요. README대로 설치한 공개 릴리스와 현재 소스로 빌드한 실행 파일, 두 경우 모두 확인해요(빠른 시작 검사). 인증서 변경은 ACME 시험 서버 Pebble로 확인했어요. [릴리스 기록](docs/releases.md)

### alpha.14에서 추가된 것

- **기존 Docker Compose 앱.** `sw compose serve`를 Compose 프로젝트 앞에 띄우면 서비스 하나를 같은 위임·승인·HTTP 증거 흐름으로 맡길 수 있어요. compose 파일은 고치지 않아요. [Compose 안내](docs/compose-backend.md)
- **공개 HTTPS 진입점.** Service에 `shearwater.io/public-host` 주석을 달고 `sw edge enable`을 켜면 80·443 포트로 내보내요. 인증서는 ACME(HTTP-01)로 받아요. [공개 진입점 안내](docs/public-entry.md)
- **Secret.** 컨테이너가 `env[].valueFrom.secretKeyRef`와 `envFrom[].secretRef`로 값을 읽어요. 값은 base64로 저장할 뿐 암호화하지 않아요.
- **새 서버를 한 번에.** 새 Ubuntu·Debian 서버에서 `sudo python3 install.py --version 버전 --host --apply`를 실행하면, containerd가 없을 때만 containerd·runc를 설치하고 IPv4 전달을 켠 뒤 systemd 서비스를 시작해요. [설치 안내 0절](docs/install.md)

이 기능들은 이 PC의 격리된 시험 환경과 새로 만든 로컬 Ubuntu VM에서 확인했어요. 실제 kubectl, 실제 Docker Compose, ACME 시험용 서버 Pebble을 썼어요. 공인 서버와 실제 Let's Encrypt 인증서로는 아직 확인하지 않았어요. [릴리스 기록](docs/releases.md)

[문제 진단하기](docs/troubleshooting.md) · [체험 결과 남기기](docs/first-try-feedback.md) · [기여하기](CONTRIBUTING.md) · [보안 제보](SECURITY.md) · [Apache 2.0 라이선스](LICENSE) · [출처 고지](NOTICE)
