# Boxplane — Hợp đồng API, dữ liệu và kế hoạch triển khai MVP

**Trạng thái** · Thiết kế kỹ thuật đề xuất. Endpoint, bảng và giao dịch dưới đây là hợp đồng để viết và review code. Khả năng thực tế của từng backend cần bằng chứng từ spike.

[Đặc tả sản phẩm](design.md) · [Ma trận 126 test case](test-plan.md)

## 1. Luồng đầu tiên cần chạy được

Operator thêm Docker Cloud và OpenSandbox, kiểm tra kết nối và cấp quyền cho project. Member chọn một trong hai kết nối để chạy cùng template. Khi setup hoàn tất, member mở terminal, upload file marker và mở preview. Operator nhìn thấy sandbox vừa tạo cạnh sandbox có sẵn trên provider. Chỉ sandbox do Boxplane tạo có các thao tác quản lý.

## 2. API giữa dashboard và Boxplane

Prefix đề xuất là `/api/v1`. Mỗi truy vấn giới hạn dữ liệu theo actor từ phiên đã xác thực. Backend lấy owner từ phiên và kiểm tra membership phía server. ID trong URL chỉ dùng để định vị tài nguyên.

| Method và route | Người gọi | Hợp đồng |
| --- | --- | --- |
| POST /connections/test | Operator | Kiểm tra endpoint, xác thực và đọc capability. Trả kết quả từng bước, che secret. |
| POST /connections | Operator | Lưu cấu hình và secret reference, tạo ID ổn định. |
| PUT /projects/{id}/connections/{connectionId} | Operator | Cấp quyền dùng kết nối. Gọi lặp cho cùng grant trả cùng kết quả. |
| GET /connections/{id}/inventory | Operator | Danh sách phân trang gồm managed, external, thời điểm snapshot và lỗi đồng bộ gần nhất. |
| POST /projects/{id}/sandboxes | Member, Operator | Nhận connection ID, template version và idempotency key. Trả 202 cùng sandbox ID và operation ID. |
| GET /operations/{id} | Chủ sandbox, Operator | Trả trạng thái, lý do và lần cập nhật cuối. Giữ quyền đọc kết quả delete qua owner/project trên operation. |
| POST /sandboxes/{id}/actions | Chủ sandbox, Operator | Nhận start, stop, resume hoặc retry-setup. Kiểm tra trạng thái và capability trước khi gửi. |
| DELETE /sandboxes/{id} | Chủ sandbox, Operator | Tạo tác vụ thu hồi; hoàn tất sau xác nhận từ backend. |
| POST /sandboxes/{id}/terminal-sessions | Chủ sandbox, Operator | Kiểm tra Ready rồi cấp vé kết nối ngắn hạn, ràng buộc actor, sandbox và phiên PTY. |
| GET, PUT /sandboxes/{id}/files/content | Chủ sandbox, Operator | Tham số path tương đối với workspace. GET stream nội dung, PUT ghi tạm và commit khi nhận đủ. |
| POST /sandboxes/{id}/previews | Chủ sandbox, Operator | Nhận port, kiểm tra Ready và trả URL riêng tư theo sandbox/port. Khi sandbox dừng, trả trạng thái cho UI. |
| PUT /sandboxes/{id}/schedule | Chủ sandbox, Operator | Lưu lịch mở, múi giờ và cấu hình idle. Kiểm tra khả năng giữ đĩa khi dừng. |

Ví dụ response tạo sandbox:

```json
{"sandboxId":"sbx_42","operationId":"op_17","state":"queued"}
```

Lỗi dùng các trường `code`, `message`, `operationId` nếu có. UI dựa vào code để chọn hành động. Ví dụ `project_budget_reached` và `provider_credit_exhausted` cho biết hai nguyên nhân khác nhau. Request trùng key nhưng khác payload trả 409. Timeout với kết quả chưa rõ trả về operation đang đối soát nếu hệ thống đã ghi nhận yêu cầu.

## 3. Dữ liệu và nguồn trạng thái

| Bản ghi | Trường hoặc ràng buộc quan trọng | Ai cập nhật |
| --- | --- | --- |
| Membership, project_connection | Unique theo project/user và project/connection | Operator qua API |
| Provider connection | Loại, endpoint, phiên bản secret, capability, thời điểm kiểm tra | Operator và worker kiểm tra |
| Template version | Unique theo tên/version, nội dung bootstrap, checksum và mapping backend | Operator phát hành |
| Sandbox | Project, owner, connection, template version, ID Differently, native ID khi xác minh, trạng thái setup | API tạo intent, worker cập nhật liên kết |
| Operation | Actor, project, sandbox, action, key, payload hash, state, thời điểm, kết quả | API và worker. Unique theo project/actor/action/key, hash bao gồm tài nguyên đích |
| Inventory snapshot | Connection, sync ID, native ID, trạng thái và thời điểm quan sát | Worker đọc provider, publish sau khi đủ mọi trang |
| Schedule occurrence | Sandbox, phiên bản lịch, thời điểm dự kiến theo UTC, operation ID | Scheduler. Unique theo sandbox và thời điểm UTC |
| Notification delivery | Event, recipient, channel, attempt, trạng thái gửi | Worker thông báo. Unique theo event/recipient/channel |

Differently giữ quota đồng thời và trạng thái cấp phát. Boxplane giữ quyền người dùng, ngân sách project, trạng thái bootstrap và quan sát inventory. Lưu trữ độc lập hai chiều trạng thái: backend có thể Running trong khi bootstrap đang Failed. Chỉ mở công cụ tương tác khi quyền hợp lệ và sandbox Ready.

## 4. Xử lý lỗi giữa chừng

1. **Create bị gửi lặp**. Trong một giao dịch, ghi sandbox intent và operation với key duy nhất. Worker lấy việc bằng lease có thời hạn. Nếu worker chết sau provider call, worker mới dùng định danh đã lưu để tra cứu upstream. Chỉ gửi lại khi upstream có idempotency hoặc khi xác minh được lần trước chưa tạo. Nếu adapter thiếu cả hai khả năng, giữ operation ở trạng thái cần đối soát.
2. **Đồng bộ inventory lỗi giữa các trang**. Ghi các trang vào snapshot đang xây dựng. Lỗi trang cuối giữ snapshot cũ ở trạng thái stale. Sau khi hoàn tất, đổi con trỏ current snapshot trong một giao dịch. Diff giữa hai snapshot chỉ dùng để cập nhật quan sát. Bản ghi external không đi vào hàng đợi thu hồi.
3. **Script mất kết nối giữa chừng**. Mỗi attempt có ID và marker kết thúc. Nếu chưa có kết quả xác minh, hiển thị Setup unknown. Worker có thể nối lại quá trình đọc kết quả. Retry thủ công chỉ mở khi biết lần trước đã kết thúc.
4. **Đến hạn tự tắt**. Kiểm tra deadline, phiên truyền file và trạng thái job lần cuối trước khi gửi stop. Hủy intent nếu phát hiện hoạt động mới. Nếu backend không thể xác nhận sandbox rảnh, giữ Running và ghi lý do. Spike phải kiểm tra khoảng đua giữa lần kiểm tra cuối và thao tác stop.
5. **Hết ngân sách khi đang chờ**. Kiểm tra lại khi dispatch yêu cầu cloud. Nếu chạm trần, ghi lý do và phát sự kiện thông báo. Một job đang chạy vẫn tuân theo chính sách vòng đời của sandbox.
6. **Mất ACK từ kênh thông báo**. Ghi sự kiện bền vững cùng thay đổi lifecycle rồi gửi bất đồng bộ. Nếu kênh ngoài đã nhận nhưng chưa trả ACK, lưu kết quả chưa xác định. Đo số lần gửi trùng có thể xảy ra khi retry. Lỗi gửi không được làm scheduler chạy lại tác vụ lifecycle.

## 5. Milestone và bằng chứng bàn giao

| Mốc | Công việc | Điều kiện hoàn tất |
| --- | --- | --- |
| M0 · Spike upstream | Pin bản Differently và hai backend. Tạo sandbox qua public API, chọn pool, đọc native ID, thử retry sau mất response | Một run cho OpenSandbox và một run cho Docker Cloud có log đối chiếu số sandbox trước/sau. Ghi quyết định adapter cho từng capability còn thiếu. |
| M1 · Inventory và quyền | Onboarding, credential, project grant, inventory theo snapshot, managed/external | PRO-01, INV-01, INV-02, INV-03, INV-06, INV-10 có evidence. Sandbox external còn tồn tại sau reconcile. |
| M2 · Provision và thiết lập | Template version, operation, bootstrap, đối soát, quota và ngân sách | LIF-01 đến LIF-12 và các case QUO P0. Retry sau timeout chỉ sinh một tài nguyên. |
| M3 · Sử dụng sandbox | Terminal, Files và HTTP preview qua browser | PTY-01 đến PTY-04, FIL-01 đến FIL-05, PRV-01 đến PRV-08. Lưu transcript, checksum, marker và trạng thái backend sau khi truy cập preview đang dừng. |
| M4 · Vòng đời tự động | Lịch mở, idle, giữ sandbox khi còn job, email và Telegram | Chạy IDA và NOT mức P0 với fake clock. Chạy lại các case có E trên backend thật. |
| M5 · Release candidate | Chạy toàn bộ P0 theo đúng backend trong ma trận, kiểm tra thu hồi và dọn tài nguyên test | Bảng kết quả theo backend có Pass/Fail/Blocked. Ghi người xử lý từng lỗi và link bằng chứng. |

## 6. Mẫu biên bản cho spike

| Trường | Nội dung cần ghi |
| --- | --- |
| Run | Commit Boxplane, phiên bản Differently, adapter, backend, cấu hình pool, ngày chạy |
| Tình huống | Test ID, điều kiện đầu, hành động, lỗi chủ động chèn nếu có |
| Quan sát | Trạng thái Boxplane, trạng thái provider, số request, checksum hoặc output |
| Kết luận | Pass, Fail, Blocked hoặc N/A kèm lý do và ảnh hưởng tới MVP |
| Cleanup | Danh sách tài nguyên của run trước/sau khi dọn, chi phí quan sát được nếu có |

Ba quyết định còn phụ thuộc bằng chứng là cách liên kết operation qua Differently sau timeout, cơ chế nhận biết sandbox thật sự rảnh, và cách cấp URL preview riêng tư không tự đánh thức sandbox. Người triển khai ghi kết quả M0 trước khi chốt chi tiết adapter trong OpenAPI và migration SQL.

## 7. Chuyển trạng thái và quyền ghi

API ghi intent và operation trong cùng giao dịch. Worker là bên ghi kết quả operation và bootstrap. Reconciler ghi trạng thái runtime quan sát qua Differently/adapter với provider reference đã xác minh. API/UI đọc cả ba chiều. Mọi cập nhật worker phải khớp operation, attempt và phiên bản bản ghi để sự kiện cũ không đảo ngược kết quả mới. Differently giữ slot đã cấp cho tới khi đủ bằng chứng giải phóng.

| Chiều | Từ → đến | Sự kiện, điều kiện và tác động | Test |
| --- | --- | --- | --- |
| Operation | mới → Queued | Cùng actor/project/action/key và payload trả operation cũ. Khác payload trả conflict. Worker chỉ dispatch một lần cho mỗi lease hợp lệ. | LIF-02, QUO-01 |
| Operation | Queued → Executing hoặc Failed | Kiểm tra quyền, capability, quota và ngân sách khi dispatch. Thiếu slot có thể tiếp tục chờ. Ghi operation ID bền vững trước provider call. | QUO-02, QUO-04, QUO-15 |
| Operation | Executing → Reconciling | Mất response, lease hết hạn sau dispatch hoặc worker restart. Giữ reservation đã có. Hết timeout riêng lẻ chưa đủ để kết luận provider đã từ chối. | LIF-03, LIF-04 |
| Operation | Reconciling → Executing, Succeeded hoặc Failed | Tra cứu bằng định danh ổn định. Replay cùng key khi idempotency còn hiệu lực hoặc đã chứng minh lần trước không tạo side effect. Nếu còn mơ hồ, giữ Reconciling và báo operator. | LIF-02, LIF-03, LIF-04 |
| Operation | Executing → Succeeded hoặc Failed | Tạo thành công khi xác nhận đúng sandbox nhận lệnh được; setup có kết quả riêng. Delete thành công khi xác nhận đúng tài nguyên đã biến mất. Từ chối cuối cùng trước cấp phát cho phép trả slot. | LIF-01, LIF-05, QUO-11 |
| Runtime | Pending → Running | Reconciler liên kết connection/native ID với intent sở hữu đã xác minh. Cập nhật sandbox dù response tạo ban đầu bị mất. | INV-09, LIF-03 |
| Runtime | Running → Stopped hoặc Paused → Running | Chỉ ghi trạng thái mới sau xác nhận của backend. Trước start/resume xét lại slot, credit và ngân sách. Stop giữ đĩa, pause giữ RAM chỉ khi capability tương ứng đã được kiểm chứng. | LIF-15, LIF-16, QUO-02 |
| Runtime | Bất kỳ → Deleted/Missing | Deleted khi đã xác nhận hoàn tất yêu cầu xóa. Missing khi runtime mất ngoài ý muốn và có bằng chứng backend đầy đủ. Giữ tombstone và lịch sử quyền. Mất relay hay sync hụt trang chỉ đánh dấu stale. | INV-06, INV-07, LIF-05, LIF-06 |
| Bootstrap | Pending → Initializing → Succeeded hoặc Failed | Attempt gắn với version và checksum. Exit 0 mở quyền sử dụng khi runtime Running. Exit lỗi giữ log và cho phép xóa. | LIF-07, LIF-08, LIF-12 |
| Bootstrap | Initializing → Unknown → Succeeded hoặc Failed | Đối soát attempt cũ trước khi retry. Chỉ khi xác minh lần trước đã kết thúc mới có thể tạo attempt mới, với lease riêng. | LIF-09, LIF-10, LIF-11 |

Ví dụ UI: runtime Running + bootstrap Failed hiển thị **Setup failed**. Runtime Running + bootstrap Succeeded + host Offline hiển thị **Host offline**, kèm trạng thái quan sát cuối. Tài nguyên external chỉ thuộc inventory, không đi vào state machine quản lý.

## 8. Capability tối thiểu theo đường kết nối

Áp dụng cho từng tổ hợp phiên bản adapter, runtime và đường truy cập trực tiếp hoặc relay. Mỗi dòng lưu trạng thái Unknown, Advertised, Verified hoặc Unsupported kèm phiên bản và evidence. Các dòng bắt buộc là điều kiện nghiệm thu cho OpenSandbox và Docker Cloud. Kết quả hiện chờ spike. Khi nâng phiên bản ảnh hưởng capability, chạy lại test trước khi chuyển sang Verified.

| Capability | Yêu cầu và hành vi khi thiếu | Test liên quan |
| --- | --- | --- |
| Create, lookup, delete và idempotency | Bắt buộc. Đối soát theo một định danh có phạm vi installation/connection. Nếu chưa chứng minh được retry an toàn, giữ operation Reconciling. | LIF-02, LIF-03, LIF-04, LIF-05 |
| List có phân trang và quyền sở hữu | Bắt buộc. Tách snapshot inventory toàn account với danh sách tài nguyên một installation quản lý. | INV-01, INV-06, INV-09, INV-10 |
| Exec và bootstrap | Bắt buộc. Nhận exit code, giữ attempt ID và phân biệt timeout với tiến trình đã kết thúc. | LIF-07, LIF-08, LIF-10 |
| PTY tương tác | Bắt buộc. Kiểm input, resize, Ctrl+C và quyền trước khi tạo session. | PTY-01, PTY-02, PTY-03, PTY-04 |
| Files | Bắt buộc. Kiểm tra workspace và tính toàn vẹn ghi file khi upload bị ngắt. | FIL-01, FIL-02, FIL-04 |
| HTTP preview riêng tư | Bắt buộc. Kiểm quyền theo sandbox/port, đọc trạng thái trước khi tạo route. Mở URL của sandbox stopped không kích hoạt wake. WebSocket hot reload kiểm riêng. | PRV-01, PRV-03, PRV-05, PRV-11 |
| Dừng giữ đĩa hoặc pause/resume | Cần ít nhất một chế độ đã xác nhận để bật cặp chức năng tự tắt/tự mở. UI hiện loại dữ liệu được giữ. | LIF-15, LIF-16, IDA-15 |
| Job và idle | Đánh giá Busy, Idle hoặc Unknown theo phạm vi quan sát. Job im lặng, transfer đang chạy hoặc mất telemetry không đủ để auto-stop. Chỉ dispatch stop khi xác nhận Idle sau lần kiểm tra cuối và có cơ chế xử lý race với job mới. Nếu thiếu bảo đảm đó, tắt chức năng tự dừng. | IDA-07, IDA-08, IDA-09, IDA-11 |
| Relay, routing và thu hồi | Bắt buộc cho host sau NAT. Agent xác thực lại đúng installation/host; kiểm quyền trước khi mở stream hoặc nhận lại input. Thu hồi làm mất hiệu lực vé cũ. | PRO-04, PTY-04, PRV-04 và PoC relay 1–4 |
| Reattach PTY do host giữ | Tùy capability. Mặc định đề xuất giữ phiên 120 giây khi mất transport. Tab cũ cần session ID và xác thực quyền mới. Không replay input chưa được xác nhận. Nếu thiếu hỗ trợ hoặc hết hạn, UI yêu cầu mở phiên mới. | PTY-07, PTY-08, PTY-10 và PoC relay 4 |
| Số dư và chi phí | Số dư chưa xác minh hiển thị Unknown. Khi provider xác nhận hết credit, áp dụng gate. Trần ngân sách cần nguồn dữ liệu chi phí đã cấu hình. | QUO-03, QUO-04, QUO-10 |

**Phiên terminal** · Đóng tab rồi mở tab mới sẽ tạo phiên mới. Bấm Kết thúc terminal đóng PTY ngay khi host nhận được yêu cầu và vô hiệu hóa vé. Khi host offline, control plane thu hồi quyền ngay, đánh dấu tác vụ đóng chờ xác nhận. Agent áp dụng thu hồi trước khi cho reconnect. Host thu dọn PTY hết hạn theo đồng hồ cục bộ. Quy tắc keepalive terminal và policy giữ sandbox chạy được đánh giá riêng.
