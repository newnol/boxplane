# M0 spike — Docker Sandboxes Cloud (backend thật)

Biên bản theo mẫu trong [implementation.md](implementation.md#6-mẫu-biên-cho-spike). Mục tiêu: chứng minh adapter lifecycle hoạt động với account thật và ghi nhận các capability ngoài scope hiện tại.

## Run

| Trường | Giá trị |
| --- | --- |
| Commit Boxplane | `ab19604` (main) + nhánh spike `feat/docker-cloud-spike` (resources mapping) |
| Docker ID | `taicorn` (PAT scope `sandbox:use`) |
| Adapter | `internal/dockercloud` (Go), production `https://connect.docker.com/sandboxes` |
| Backend | Sandbox `sbx_001m8z67b4ng470cs3tjst9ayg1` (displayName `boxplane`), image `docker/sandbox-templates:shell-docker`, 8 CPU / 16384 MiB |
| Ngày chạy | 2026-12-04 |

## Quan sát theo tình huống

### PAT → access token (hợp đồng credential)

- `POST https://hub.docker.com/v2/auth/token` với `{"identifier":"taicorn","secret":"<PAT>"}` trả `access_token` (2977 byte).
- Token sống **900 giây** (exp−iat = 900s). Adapter hiện yêu cầu access token tươi; việc refresh là trách nhiệm của caller — khớp ghi chú trong [adapter README](../internal/dockercloud/README.md).

### Lifecycle qua management API

- `GET /v1/sandboxes/{id}` trả `core.status` (`running`/`stopped`), `core.etag`, `core.resources`, `core.endpoint`. Sandbox trước đó ở `stopped` được `POST /v1/sandboxes/{id}/start` (kèm `If-Match: <etag>`) → `202` `starting` → `running`.
- `effectiveFeatures`: `stopMemoryOutcome: preserve`, `autoResume: true`, `initialTimeout: 3600s`, `onTimeout: stop`, `resumeTimeout: 3600s`. Sandbox tự **stop sau 1 giờ idle**; endpoint vẫn route và có thể start lại.
- Field `resources` khi create được chấp nhận: `{"cpus":8,"memoryMib":"16384"}` → sandbox 8 CPU / 16 GB. `memoryMib` trên wire là **string**. Nhánh spike thêm `TemplateResources` để adapter gửi field này.

### Publish port (ngoài scope adapter)

- `POST /v1/sandboxes/{sandbox}/ports` với `{"port":{"number":8080}}` → `201`, trả `url` công khai dạng `https://{port}-{sbx-id}.sbx.sandboxes-cloud.docker.com`. Port chưa publish trả `404 Port not found`; chưa có gì nghe trên port trả `502 Port unavailable`.

### Endpoint credentials + exec (đường cho M3)

- `POST /v1/sandboxes/{sandbox}/endpoint-credentials` với `{"permissions":["sandboxesExec","sandboxesFilesRead","sandboxesFilesWrite"],"ttl":"300s"}` → scoped JWT, `audience: docker.sandboxes.endpoint.prod`, TTL tối đa **300s**. Enum permission hợp lệ: `sandboxesExec`, `sandboxesFilesRead`, `sandboxesFilesWrite`.
- Endpoint của sandbox (ví dụ `https://21417-{sbx-id}.sbx.sandboxes-cloud.docker.com`) công bố capability `createProcess`, `exec`, `interact`, `getProcess`, `listProcesses`, `readOutput`, `signal`, `upload`, `download`, `writeFile`, `readFile`, `mkdir`, `move`, `remove`, `stat`, `list`.
- Exec chạy được: `POST {endpoint}/v1/processes` với `{"cmd":["uname","-a"]}` → `201` process; `GET /v1/processes/{uid}` trả `exitCode` khi `exited`; `GET /v1/processes/{uid}/output` trả chunk base64 (`stream: stdout`). Đây là nền cho PTY/files ở M3, xác thực bằng scoped credential trên từng sandbox.

### Deploy Boxplane trong sandbox (dùng làm môi trường demo)

- Exec user là `agent` (uid 1000, nhóm `docker`); `shell-docker` có Docker-in-Docker (Docker 29.9.2, Compose v5.6.1), git, 30 GB đĩa.
- `git clone` + `docker compose up -d --build` chạy OK; sau khi publish port 8080, kiểm tra **từ bên ngoài**: dashboard `200`, REST `POST /api/v1/projects/demo/sandboxes` → operation `succeeded`, inventory trả managed sandbox, `POST /mcp` trả `tools/list` và `create_sandbox` tạo sandbox queued.

## Kết luận

| Khả năng | Kết quả | Ghi chú |
| --- | --- | --- |
| PAT exchange, token TTL | **Pass** | 900s; adapter không đổi — caller cấp access token |
| Create/get/start/list + If-Match | **Pass** | Hợp đồng adapter khớp API thật |
| `resources` khi create | **Pass** | Thêm `TemplateResources` trong nhánh spike |
| Idempotency-Key | **Verified ở hợp đồng** | Header chấp nhận; chưa đo replay giữa chừng |
| Ports, endpoint credentials, exec | **Pass (ngoài scope adapter)** | Ghi nhận cho M3: exec + scoped credential là đường PTY/files/preview |
| Deploy Boxplane trên backend thật | **Pass** | Demo sống ở URL port đã publish; tự stop sau 1h idle |

Ảnh hưởng tới MVP: không cần đổi hợp đồng adapter ngoài `resources`. Định danh liên kết sau timeout (LIF-03) vẫn dựa `boxplane.operation_id` label + `Lookup` — cần thêm run riêng đo replay Idempotency-Key.

## Cleanup

- Sandbox `sbx_001m8z67b4ng470cs3tjst9ayg1` **giữ lại**: đó là host của deployment demo Boxplane (không phải tài nguyên test). Tự stop sau 1 giờ idle, có `autoResume` để start lại.
- Không sandbox test nào được tạo riêng trong run này; hai fixture sandbox trong state của deployment demo do smoke tạo (có thể xoá qua dashboard).
- PAT chỉ nằm trong `/tmp` của máy local (chmod 600), không commit vào repo.
