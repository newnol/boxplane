# Boxplane — Research và kế hoạch kiểm thử MVP

**Trạng thái** · Đặc tả kiểm thử. Các case chưa được chạy trên Boxplane.  
**Phạm vi** · 126 case trong 10 nhóm, gồm 78 P0, 46 P1 và 2 P2.  
**Thiết kế gốc** · [Boxplane design](design.md), phiên bản 6 tại thời điểm lập tài liệu.

## 1. Nghiên cứu upstream

Các hàng ghi phần đã đọc và cách chuyển thành test Boxplane. Blob SHA ghi nhận nội dung đã đọc tại thời điểm nghiên cứu.

| ID | Repo và nguồn | Cách áp dụng cho Boxplane | Blob SHA |
| --- | --- | --- | --- |
| R1 | [Differently](https://github.com/different-ai/differently/blob/main/test/e2e/e2e_test.go) | Đọc Go test thực tế. Kế thừa pattern kiểm chứng quota nhả slot, exec, binary files, drift, cleanup, unsupported capability và đổi provider key. TestIdleAutoStopAndWake và TestIdlePauseAndWakeThroughPortURL xác nhận có luồng wake ở upstream. Boxplane cần case riêng chứng minh preview không wake. | `327adc5d22a8cae6a0ea3b93aa95ad382969b0db` |
| R2 | [Differently E2E](https://github.com/different-ai/differently/blob/main/test/e2e/README.md) | Compose chạy Postgres, control plane và backend thật. Test gọi cả API công khai và backend để đối chiếu trạng thái. Phân loại capability theo runtime, ghi rõ lý do skip. | `86b88b9eb9049fcbc5dac3e13c29539e08e83000` |
| R3 | [OpenSandbox E2E](https://github.com/opensandbox-group/OpenSandbox/blob/main/tests/python/tests/test_sandbox_e2e.py) | Đọc test lifecycle/health/expiry, command status/log/env, Bash session, filesystem và volume. Kiểm tra trên Boxplane xem phiên Bash của backend có thực sự đáp ứng hợp đồng PTY sau lớp adapter. | `7e7e6817140c1da3b96444ebf3bbfc41a2c56083` |
| R4 | [Coder test tooling](https://github.com/coder/coder/blob/main/contributing/backend.md) | Test helpers cho PTY, backend, database và fake clock. Dùng fake clock cho lịch/TTL, còn browser test và PTY thật cho input, resize, ngắt lệnh. | `75710764dd07d2a832889f98fda7ec770e65490e` |
| R5 | [Coder app URL](https://github.com/coder/coder/blob/main/coderd/workspaceapps/appurl/appurl_test.go) | Test URL generation, parse và round trip. Áp dụng kiểm tra URL tới đúng sandbox/port và fixture dùng origin riêng. | `d2bf3264942f829ffb45ffa8fda7ec770e65490e` |
| R6 | [Kubernetes SIGs Agent Sandbox](https://github.com/kubernetes-sigs/agent-sandbox/blob/main/docs/testing.md) | Tham khảo cách tổ chức unit, race detector, E2E trên kind và benchmark độc lập. Áp dụng mô hình tách môi trường và bài đo, không đưa Kubernetes vào yêu cầu MVP. | `760f132619ceea71fa5fced896b2db7b8f744a78` |
| R7 | [Daytona Clients](https://github.com/daytona/clients) | README mô tả E2E với API key và API URL. Dùng làm tham chiếu cho live cloud suite có tài khoản riêng. Chưa đối chiếu test source của Daytona. | `6e602d9c213f00e2694f506c382fb0a2a5797cf6` |

Upstream Differently có luồng truy cập port URL đánh thức sandbox. Boxplane yêu cầu hành vi riêng ở preview khi sandbox đã stop hoặc pause, vì vậy cần đo cả trạng thái backend lẫn số lệnh resume. OpenSandbox có E2E cho Bash session. Boxplane cần kiểm chứng riêng rằng luồng dashboard thực sự chuyển được input, Ctrl+C và thay đổi kích thước PTY xuyên qua các lớp trung gian.

## 2. Tầng kiểm thử và fixture

| Mã | Tầng kiểm thử |
| --- | --- |
| U | Unit với fake clock hoặc bảng dữ liệu, dùng cho ngưỡng, parser và lịch. |
| I | Integration với API Boxplane, Postgres và provider fixture. Chèn lỗi hoặc restart ở điểm đã định. |
| C | Contract chung theo adapter. Kiểm tra request, response, capability và mapping lỗi. |
| B | Browser test. Nếu đi cùng E, browser kết nối stack thật. |
| E | E2E với runtime thật. So sánh API Boxplane và trạng thái provider khi cần xác minh side effect. |

**Backend** · F là provider fixture, O là OpenSandbox tự host thật, D là Docker Cloud bằng tài khoản test, X là custom adapter fixture, PR và BX dành cho Prized và Boxd. Dấu * chỉ capability tùy chọn. Case O+D chạy riêng trên từng backend. Với case I+E, chèn lỗi ở fixture và xác minh đường chạy tương ứng trên backend thật. Với B+E, xác minh thao tác từ browser tới backend thật.

**Ưu tiên** · P0 là điều kiện nghiệm thu đề xuất. P1 là regression cần có trước khi tăng phạm vi phát hành. P2 dành cho soak và provider tiếp theo. Với PTY, Files và HTTP Preview, thiếu capability phải ghi `Blocked` cùng bằng chứng, vì đây là tiêu chí MVP. Capability tùy chọn có thể ghi `N/A` theo backend.

| Fixture | Dữ liệu cần chuẩn bị |
| --- | --- |
| RBAC và inventory | Một operator. Project A có hai member, B có một member. Mỗi member có một sandbox. Thêm sandbox tạo ngoài Boxplane, hai kết nối có native ID trùng và sơ đồ cấp quyền theo project. |
| Template và workspace | `go-dev@v1` ghi marker, `v2` ghi marker khác. Script trả lỗi, job không in log, file nhị phân có SHA-256 cố định, workspace có file cũ và fixture ngoài workspace. |
| Preview | Hai HTTP server trả marker khác nhau trên 3000 và 3001. Một sandbox khác cũng nghe 3000. Có asset tương đối, redirect và WebSocket echo nếu hỗ trợ. |
| Thời gian và tiền | Fake clock, `Asia/Ho_Chi_Minh`, lịch 08:00, idle 30 phút, báo trước 5 phút. Quota 2 và các trạng thái credit rõ, chưa biết hoặc provider từ chối. |
| Fault và thông báo | Fake provider ghi request, chèn mất response sau commit, lỗi giữa trang, 429 và 503. Email và Telegram dùng đích test. |

**Bằng chứng mỗi lần chạy** · Ghi case ID, kết quả `Pass / Fail / Blocked / N/A`, backend, phiên bản Boxplane/Differently/adapter, thời gian, lý do và artifact. Với lifecycle và quota, lưu trạng thái Boxplane, số slot, số request provider và trạng thái backend trước/sau. Với terminal, Files và Preview, lưu transcript, checksum hoặc marker. Bằng chứng dùng dữ liệu fixture và bỏ credential.

## 3. Ma trận test

### Provider, onboarding và capability

Nguồn đối chiếu · R1, R2

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| PRO-01 | P0 | Cài mới và tạo kết nối hai backend | Operator test và lưu Docker Cloud, OpenSandbox; cả hai Healthy và có ID riêng | E+B | O+D |
| PRO-02 | P0 | Credential sai khi test kết nối | Từ chối lưu như Healthy, báo lỗi xác thực, không tạo tài nguyên | C | O+D |
| PRO-03 | P1 | Provider timeout, 429 hoặc 503 | Ba fixture trả đúng nhóm lỗi; backoff hữu hạn, tôn trọng Retry-After nếu có | C | O+D |
| PRO-04 | P0 | Project chưa được cấp kết nối | Từ chối tạo qua API và không gọi backend | I | F |
| PRO-05 | P0 | Rotate key đúng khi đang có sandbox | Kết nối hoạt động bằng key mới và inventory giữ nguyên định danh | E | O+D |
| PRO-06 | P1 | Rotate key sai | Báo lỗi; lần cập nhật thất bại giữ cấu hình credential đang dùng | I | F |
| PRO-07 | P0 | Hai account cùng loại có native ID trùng | Tách record theo connection ID, không dùng credential của account kia | I | F |
| PRO-08 | P0 | Custom adapter dùng TLS và contract hợp lệ | Health/capability được đọc, chỉ được bật tính năng provider công bố | C | X |
| PRO-09 | P0 | Custom adapter báo phiên bản contract khác | Báo phiên bản không tương thích trước khi cấp cho project | C | X |
| PRO-10 | P1 | Custom adapter không hỗ trợ Files hoặc Preview | UI ẩn nút tương ứng; API trả unsupported khi gọi trực tiếp | I+B | X |
| PRO-11 | P1 | Một provider down và một provider khỏe | Inventory đánh dấu stale đúng kết nối và provider khỏe vẫn cấp phát được | I | F |
| PRO-12 | P1 | Lỗi gửi credential tới provider | Log, audit và error payload không chứa giá trị token | I | F |

### Inventory và quyền sở hữu

Nguồn đối chiếu · R1, R2

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| INV-01 | P0 | Sandbox tạo trực tiếp cạnh sandbox managed | Operator thấy cả hai; chỉ sandbox managed có quyền thay đổi | E+B | O+D |
| INV-02 | P0 | Member gửi thao tác tới sandbox của member khác cùng project | Từ chối exec, files, terminal, preview, delete, start và stop; không có provider call | I | F |
| INV-03 | P0 | Member biết ID sandbox của project khác | Get và các thao tác từ chối; danh sách không trả sandbox đó | I | F |
| INV-04 | P0 | Operator đọc inventory hai kết nối | Mỗi hàng hiện đúng provider, account và trạng thái | B | F |
| INV-05 | P0 | Member đọc inventory toàn account | Không trả hàng unmanaged, cấu hình kết nối hoặc credential | I | F |
| INV-06 | P0 | Đồng bộ 3 trang, trang giữa lỗi | Giữ snapshot hoàn chỉnh gần nhất, đánh dấu stale; không xóa hàng | I | F |
| INV-07 | P0 | Đồng bộ hoàn chỉnh sau khi backend xóa một sandbox | Một hàng chuyển missing/removed, sandbox khác giữ nguyên | E | O+D |
| INV-08 | P0 | Provider trả cùng hàng ở hai trang | Kết quả có một hàng cho mỗi cặp connection/native ID | I | F |
| INV-09 | P0 | Create timeout rồi inventory thấy tên trùng | Không nhận tài nguyên chỉ dựa vào tên hoặc label; chờ liên kết xác minh | I | F |
| INV-10 | P0 | Sandbox ngoài tồn tại khi reconcile Differently | Sandbox vẫn còn ở backend và inventory; không đi vào cleanup của installation | E | O |
| INV-11 | P1 | Operator truy cập sandbox managed của project khác | Thao tác đúng policy và audit ghi actor thực tế | I | F |

### Lifecycle, đối soát và bootstrap

Nguồn đối chiếu · R1, R2, R3

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| LIF-01 | P0 | Tạo go-dev@v1 trên backend được chọn | Provider thực tế đúng với lựa chọn; sandbox Ready sau setup thành công | E | O+D |
| LIF-02 | P0 | Một sandbox ngừng ở Creating, có retry | Cùng operation ID ánh xạ một ID backend, không có bản sao | I+E | O+D |
| LIF-03 | P0 | Backend tạo xong nhưng response bị mất | Đối soát tìm đúng một tài nguyên, slot chỉ tính một lần | I | F |
| LIF-04 | P0 | Restart control plane giữa create và lưu provider ID | Hồi phục liên kết và trạng thái, kiểm kê backend không có tài nguyên trùng | I | F |
| LIF-05 | P0 | Delete timeout và gọi lại | Xóa idempotent; slot chỉ được nhả khi xác nhận ngừng/chấm dứt | I+E | O+D |
| LIF-06 | P0 | Sandbox managed bị xóa ngoài Boxplane | Đối soát cập nhật trạng thái và giải phóng slot, giữ lịch sử | E | O+D |
| LIF-07 | P0 | Lệnh sau setup thành công | Marker do bootstrap tạo tồn tại; lệnh đọc marker trả exit 0 | E | O+D |
| LIF-08 | P0 | Bootstrap exit khác 0 | Hiện Setup failed, xem được log, vẫn có quyền xóa | I+E | O+D |
| LIF-09 | P0 | Bootstrap timeout | Kết quả không thành Ready; trạng thái cho biết lần chạy đã dừng hay chưa xác định | I | F |
| LIF-10 | P0 | Worker chết lúc script đang chạy | Setup unknown; đối soát kết quả trước khi cho retry | I | F |
| LIF-11 | P0 | Hai lần retry setup đồng thời | Chỉ một lần được thực thi; ghi kết quả theo attempt ID | I | F |
| LIF-12 | P1 | Template có v2 trong lúc sandbox v1 đang setup | Sandbox cũ dùng checksum của v1; sandbox mới chọn v2 dùng nội dung v2 | I | F |
| LIF-13 | P1 | Image lỗi hoặc kit không tồn tại | Báo lỗi cấu hình sandbox và pool vẫn xử lý được sandbox hợp lệ | I+E | O+D |
| LIF-14 | P1 | Template yêu cầu sudo hoặc capability chưa có | Chặn trước create và hiển thị yêu cầu chưa đáp ứng | C | O+D |
| LIF-15 | P1 | Stop/start giữ đĩa khi có capability | SHA-256 file workspace sau khi mở lại khớp trước stop | E | O+D* |
| LIF-16 | P1 | Pause/resume khi quảng bá giữ RAM | Giữ tiến trình và marker trong bộ nhớ đã xác nhận trước pause | E | O+D* |
| LIF-17 | P1 | Hành động lifecycle không hỗ trợ | API trả unsupported rõ ràng, backend không nhận thao tác thay thế | C | O+D+X |
| LIF-18 | P1 | TTL hết hạn khi đang xếp hàng | TTL chạy tính từ lúc backend sẵn sàng; hàng đợi không tiêu TTL | I | F |

### Quota, credit và ngân sách

Nguồn đối chiếu · R1, R2

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| QUO-01 | P0 | Quota project 2 với 10 create đồng thời | Tối đa hai slot được giữ; các yêu cầu còn lại chờ hoặc bị từ chối đúng cấu hình | I | F |
| QUO-02 | P0 | Create và resume đồng thời tranh slot cuối | Chỉ một request được nhận; không vượt giới hạn | I | F |
| QUO-03 | P0 | Quota đủ nhưng provider hết credit | Create/start/resume bị chặn và reason riêng hiện trên UI | I+B | F |
| QUO-04 | P0 | Đúng ngưỡng ngân sách tháng | Create/start/resume cloud bị chặn đúng ranh giới, gồm scheduled start | I | F |
| QUO-05 | P0 | Giá trị ngay dưới ngưỡng ngân sách | Đi qua gate ngân sách, tiếp tục tuân thủ quota và credit | U | F |
| QUO-06 | P0 | Hết credit và trần ngân sách còn dư | Ghi rõ nguyên nhân provider, không hiện nhầm lỗi quota nội bộ | I | F |
| QUO-07 | P0 | Trần ngân sách đã chạm, đổi sang account cloud khác | Vẫn chặn ở cấp project; không gửi yêu cầu cấp phát | I | F |
| QUO-08 | P0 | Ngân sách cloud bị chặn rồi chọn self-hosted | Self-hosted vẫn được xét quota tài nguyên riêng | I | F |
| QUO-09 | P0 | Project chạm trần khi một job đã chạy | Sandbox đang chạy không bị dừng do budget gate | I | F |
| QUO-10 | P0 | Provider không có API số dư hoặc snapshot đã stale | Hiện Chưa có dữ liệu; không đoán số dư bằng 0; còn kiểm tra quota/budget có dữ liệu | I | F |
| QUO-11 | P0 | Provider trả lỗi credit sau khi Boxplane đã giữ slot | Không auto-retry liên tục và giải phóng slot khi xác nhận không có sandbox | I | F |
| QUO-12 | P1 | Chuyển kỳ tháng với fake clock | Gate dùng đúng kỳ; log kỳ trước vẫn còn; lần mở mới được xét lại | U+I | F |
| QUO-13 | P1 | Operator tăng trần hoặc provider đã có credit | Yêu cầu mới được đánh giá lại; job schedule cũ không bị phát lại trùng | I | F |
| QUO-14 | P1 | Sandbox unmanaged đang chiếm slot provider | Có trong usage quan sát của account; quota nội bộ project không tăng | I+E | O+D |
| QUO-15 | P1 | Hết slot, hàng đợi, sau đó giải phóng tài nguyên | Yêu cầu hợp lệ tiếp theo nhận slot; ngân sách kiểm tra lại khi dispatch | I+E | O+D |

### Lịch tự mở, idle và job protection

Nguồn đối chiếu · R1, R4

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| IDA-01 | P0 | Lịch 08:00 thứ Hai Asia/Ho_Chi_Minh | Fake clock tạo đúng một occurrence và đúng giờ UTC tương ứng | U+I | F |
| IDA-02 | P0 | Hai scheduler worker nhận cùng occurrence | Chỉ một start/resume được gửi theo occurrence ID | I | F |
| IDA-03 | P0 | Đã Running khi đến lịch | Occurrence ghi hoàn thành, không tạo sandbox hoặc mở thêm slot | I | F |
| IDA-04 | P0 | Lịch mở gặp quota, credit hoặc budget | Quota có thể chờ theo cấu hình; credit/budget báo bị chặn đúng reason | I | F |
| IDA-05 | P0 | 25 phút và 30 phút rảnh | Fake clock phát cảnh báo một lần ở phút 25 và gửi stop ở phút 30 | I | F |
| IDA-06 | P0 | Activity mới ở phút 29:59 | Hủy lần tắt cũ, đếm lại theo thời điểm hoạt động | I | F |
| IDA-07 | P0 | Job không có log vẫn Running | Không tắt; hiển thị lý do, bắt đầu chu kỳ mới sau khi job kết thúc | I+E | O+D |
| IDA-08 | P0 | Job xuất hiện sau khi cảnh báo nhưng trước khi stop | Kiểm tra lại trước thao tác và hủy stop | I | F |
| IDA-09 | P0 | Backend không xác định được job qua SSH hoặc khi agent mất kết nối | Giữ trạng thái Running và hiển thị vì sao chưa tự tắt | I | F |
| IDA-10 | P0 | Terminal chờ nhập với tín hiệu job đã kết thúc | Tính rảnh, đi qua cảnh báo và tự tắt theo cấu hình | I+B | F |
| IDA-11 | P0 | Terminal input hoặc transfer file đang hoạt động | Không tự tắt giữa hoạt động, sau đó tính lại cửa sổ rảnh | I+E | O+D |
| IDA-12 | P0 | Người dùng chọn Giữ sandbox hoạt động sau cảnh báo | Lần stop đang chờ bị hủy; UI phản ánh mốc tiếp theo hoặc chế độ giữ | I+B | F |
| IDA-13 | P1 | Worker restart sau cảnh báo trước khi tắt | Hồi phục deadline, không gửi cảnh báo trùng và kiểm tra lại job | I | F |
| IDA-14 | P1 | Timezone có giờ lặp hoặc giờ không tồn tại | Fixture khóa quyết định DST trước khi mở rộng lịch lặp; mỗi occurrence tối đa một start | U | F |
| IDA-15 | P1 | Backend chỉ hỗ trợ xóa | Không cho bật idle stop hoặc scheduled resume | I+B | X |
| IDA-16 | P1 | Một lần start đang pending và người dùng nhấn start | Gắn cùng operation đang xử lý, chỉ gọi provider một lần | I | F |

### Terminal tương tác

Nguồn đối chiếu · R3, R4

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| PTY-01 | P0 | Mở terminal trên sandbox Ready của cả hai backend | PTY thật thấy prompt và output tiến dần; lệnh tương tác nhận input | B+E | O+D |
| PTY-02 | P0 | Chạy lệnh chờ rồi Ctrl+C | Lệnh foreground bị ngắt, shell vẫn nhận lệnh tiếp | B+E | O+D |
| PTY-03 | P0 | Resize 80x24 thành 120x40 | Lệnh stty trong sandbox xác nhận kích thước mới | B+E | O+D |
| PTY-04 | P0 | Terminal mở vào sandbox khác quyền | Handshake từ chối, không cấp session hoặc gọi backend | I+B | F |
| PTY-05 | P0 | Sandbox stopped hoặc setup failed | Không mở PTY; UI hiện lý do theo trạng thái | I+B | F |
| PTY-06 | P1 | Input UTF-8 và nhiều dòng | Output giữ byte/ký tự đúng; fixture xác minh kết quả trong sandbox | B+E | O+D |
| PTY-07 | P1 | Provider stream đóng giữa lệnh | Tab cũ chỉ reattach nếu host hỗ trợ và quyền còn hiệu lực. Trong cửa sổ 120 giây, kiểm tra PID không đổi, số PTY không tăng và input không lặp. Sau hạn mở phiên mới; khi thu hồi, vé cũ bị từ chối | I+B | F |
| PTY-08 | P1 | Đóng tab rồi mở terminal mới | Có phiên mới hợp lệ; phiên cũ không được gắn lại trong MVP | B | O+D |
| PTY-09 | P1 | Sandbox bị stop hoặc delete lúc có PTY | Phiên kết thúc, UI cập nhật trạng thái, không để kết nối treo | I+E | O+D |
| PTY-10 | P1 | Hai sandbox mở PTY đồng thời | Input, output và resize chỉ đến đúng phiên | I+B | F |

### Upload, download và workspace

Nguồn đối chiếu · R1, R3

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| FIL-01 | P0 | Upload binary rồi download từ dashboard | SHA-256 trùng trên client và backend, tên file đúng | B+E | O+D |
| FIL-02 | P0 | Upload lỗi hoặc hủy giữa chừng | File đích cũ giữ nguyên checksum; không còn file tạm sau cleanup | I+E | O+D |
| FIL-03 | P0 | Xác nhận ghi đè và hủy xác nhận | Hủy giữ file cũ; xác nhận mới thay file bằng nội dung đủ | B+E | O+D |
| FIL-04 | P0 | Yêu cầu tới file ngoài workspace hoặc symlink trỏ ra ngoài | API từ chối; fixture ngoài workspace giữ nguyên | I+E | O+D |
| FIL-05 | P0 | Yêu cầu Files ở sandbox không có quyền hoặc chưa Ready | Từ chối, backend không được gọi | I | F |
| FIL-06 | P1 | Truyền file bằng ngưỡng và vượt ngưỡng | Bằng giới hạn thành công; vượt giới hạn bị từ chối với limit áp dụng | C+E | O+D |
| FIL-07 | P1 | File rỗng, Unicode, dấu cách và tên dài hợp lệ | List và download trả đúng tên và nội dung | C+E | O+D |
| FIL-08 | P1 | Duyệt workspace rỗng và thư mục con | Breadcrumb đúng, sandbox/provider lỗi hiện thông báo thích hợp | B | O+D |
| FIL-09 | P1 | Upload khi disk đầy hoặc thư mục chỉ đọc | Báo lỗi, dữ liệu cũ được giữ và không báo thành công | I+E | O+D |
| FIL-10 | P1 | Hai upload cùng đích, ghi đè chưa được xác nhận | Chỉ lần ghi hợp lệ hoàn tất; không xuất hiện file trộn byte | I | F |
| FIL-11 | P1 | Tải file lớn trong giới hạn backend | Checksum đúng, quá trình stream không giữ toàn bộ file trong bộ nhớ API | E | O+D |

### Web Preview riêng tư

Nguồn đối chiếu · R1, R5

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| PRV-01 | P0 | App A ở 3000 và app B ở 3001 | Link tới đúng cặp sandbox/port; hai app trả marker khác nhau | B+E | O+D |
| PRV-02 | P0 | Một sandbox khác cũng có app port 3000 | Preview của mỗi sandbox trả marker đúng với sandbox của mình | B+E | O+D |
| PRV-03 | P0 | Preview được mở ngoài session có quyền | Từ chối truy cập; app backend không nhận request | I+B | F |
| PRV-04 | P0 | Xóa quyền trong lúc link preview còn hiệu lực | Request tiếp theo bị từ chối theo policy; kết nối được thu hồi theo quy tắc thiết kế | I+B | F |
| PRV-05 | P0 | Mở preview khi sandbox đã stop/pause | UI báo trạng thái; bộ đếm start/resume giữ nguyên và backend còn stopped | B+E | O+D |
| PRV-06 | P0 | Xóa sandbox khi link preview tồn tại | Link trả trạng thái hết hiệu lực và không đi tới tài nguyên khác | I+E | O+D |
| PRV-07 | P0 | Preview và dashboard dùng hai origin | App fixture không nhận cookie dashboard hay credential provider | B+E | O+D |
| PRV-08 | P0 | Port chưa lắng nghe hoặc provider không kết nối được | UI phân biệt trạng thái ứng dụng và provider, không tự khởi động sandbox | B+E | O+D |
| PRV-09 | P1 | Port 0, 65536 hoặc chuỗi không phải số | API từ chối sớm, không gửi yêu cầu proxy | U+I | F |
| PRV-10 | P1 | HTTP path, query, redirect và asset tương đối | App nhận đúng path/query; browser mở asset đúng origin preview | B+E | O+D |
| PRV-11 | P1 | WebSocket hot reload qua preview | Nếu spike xác nhận capability, handshake và gửi nhận marker thành công trên cả hai backend | E | O+D* |
| PRV-12 | P1 | Heartbeat hoặc WebSocket đang mở nhưng không có activity | Không reset idle chỉ vì kết nối tồn tại hoặc heartbeat | I | F |
| PRV-13 | P1 | Backend mất kết nối trong HTTP response | Kết thúc với lỗi rõ, yêu cầu khác không bị chặn | I | F |

### Thông báo email và Telegram

Nguồn đối chiếu · Thiết kế Boxplane

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| NOT-01 | P0 | Dashboard đóng, email và Telegram đều bật | Cảnh báo gửi đúng một lần cho từng kênh, đúng người nhận | I | F |
| NOT-02 | P0 | Một kênh bật, một kênh tắt | Chỉ gửi qua kênh bật; dashboard vẫn ghi sự kiện | I | F |
| NOT-03 | P0 | Tự mở bị chặn bởi quota, credit, budget hoặc provider lỗi | Mỗi fixture ghi đúng reason trong dashboard và thông báo | I | F |
| NOT-04 | P0 | Notification worker bị lỗi | Lifecycle tiếp tục theo policy; lỗi gửi có trạng thái và retry giới hạn | I | F |
| NOT-05 | P0 | Link giữ sandbox hoạt động được mở bởi người khác | Yêu cầu đăng nhập và quyền đúng; không thay đổi sandbox | I+B | F |
| NOT-06 | P1 | Event giống nhau được xử lý lại sau restart | Dedup theo sự kiện và kênh theo trạng thái lưu được | I | F |
| NOT-07 | P1 | Job còn chạy ở nhiều lượt kiểm tra idle | Thông báo hoãn một lần cho cùng lần chạm ngưỡng | I | F |
| NOT-08 | P1 | Người nhận thay email/chat chưa xác minh | Không gửi thông báo sandbox tới đích chưa xác minh | I | F |
| NOT-09 | P1 | Provider trả lỗi có dữ liệu nhạy cảm | Thông báo chỉ có trường đã cho phép, không có token hoặc stdout | I | F |

### Vận hành, độ ổn định và chi phí kiểm thử

Nguồn đối chiếu · R2, R4, R6, R7

| ID | Ưu tiên | Kịch bản | Tiêu chí pass | Tầng | Backend |
| --- | --- | --- | --- | --- | --- |
| OPS-01 | P0 | Restart Boxplane giữa hai bước cấp phát hoặc thu hồi | Trạng thái hồi phục từ dữ liệu bền vững; bằng chứng provider và quota nhất quán | I | F |
| OPS-02 | P0 | Chạy cloud suite với account kiểm thử | Mọi tài nguyên test được gắn run ID; teardown xác minh không còn sandbox của run | E | D |
| OPS-03 | P0 | Teardown khi test bị hủy | Cleanup độc lập dọn đúng tài nguyên của run, giữ tài nguyên fixture unmanaged được đánh dấu giữ lại | E | O+D |
| OPS-04 | P0 | Khôi phục database từ backup kiểm thử | Kết nối và mapping khôi phục đúng; đối soát không xóa nhầm tài nguyên | I | F |
| OPS-05 | P1 | Hai lần deploy với phiên bản Differently đã pin | Contract smoke chạy đầy đủ và thông báo phiên bản trong evidence | I+E | O+D |
| OPS-06 | P1 | Inventory lớn qua nhiều trang trong lúc create | Hoàn tất snapshot nhất quán và không chặn workflow create | I | F |
| OPS-07 | P1 | Đo p50/p95 create-to-ready, PTY và preview | Xuất riêng theo backend; ghi phiên bản, region, số mẫu và lỗi | E | O+D |
| OPS-08 | P1 | Chạy race detector với quota, scheduler và session | Không phát hiện race hoặc phát lệnh lifecycle trùng qua invariant assertions | I | F |
| OPS-09 | P1 | Trace một lần tạo đến backend | Request ID, operation ID, sandbox ID và provider reference liên kết được; evidence không chứa secret | I+E | O+D |
| OPS-10 | P2 | Soak có nhiều chu kỳ start/idle/stop và reboot control plane | Đếm drift, tài nguyên thất lạc, slot và phiên rò rỉ theo từng vòng | E | O+D |
| OPS-11 | P2 | Contract extension cho adapter Prized và Boxd | Mỗi tích hợp vượt cùng core suite và bổ sung test riêng theo capability | C+E | PR+BX |

## 4. Thứ tự thực thi đề xuất

1. **Spike trên hai backend** · Chạy cùng một luồng tạo sandbox, bootstrap, PTY, upload/download binary, web preview riêng tư và stop giữ dữ liệu. Sau stop, gọi preview và đối chiếu trace provider. Kiểm tra tín hiệu phân biệt shell rảnh, job im lặng, job ngoài Boxplane và mất status. Boxplane giữ sandbox chạy khi thiếu bằng chứng đang rảnh.
2. **Mỗi PR** · Unit, integration và contract với fixture. Chạy browser smoke trên stack local cho thay đổi dashboard. Dùng fake clock cho lịch, kỳ ngân sách và ngưỡng idle.
3. **Trước release** · Chạy P0 trên từng backend được chỉ định. Xác minh no-wake, checksum khi upload bị ngắt, không tạo trùng sau timeout và xử lý sandbox ngoài inventory. Tài khoản cloud test dùng giới hạn tài nguyên, run ID và teardown chạy độc lập. Test hết credit và chạm budget dùng fixture.
4. **Định kỳ khi đã có CI** · Chạy live cloud và soak, ghi p50/p95 theo backend, kiểm kê sandbox còn sót và đặt SLO sau khi có baseline.

## 5. Câu hỏi kỹ thuật cần chốt bằng bằng chứng

| Hạng mục | Bằng chứng cần thu |
| --- | --- |
| Terminal xuyên adapter | Input, Ctrl+C, resize và cleanup phiên trên hai backend. |
| Preview và WebSocket | Quyền preview, stop không gây wake và kết quả WebSocket hot reload theo backend. |
| Upload và ghi đè | Backend vẫn giữ checksum cũ khi ngắt upload gần cuối và dọn file tạm. |
| Idle và lifecycle | Tín hiệu job quan sát được, các trường hợp Boxplane giữ sandbox chạy và dữ liệu còn lại sau stop. |
| Lịch lặp qua DST | Chính sách giờ bị lặp hoặc bị bỏ qua trước khi dùng làm kỳ vọng test. |
| Thông báo sau restart | Xác minh retry từ trạng thái đã lưu. Nếu kênh nhận nhưng mất ACK, ghi rõ giới hạn chống gửi trùng. |
