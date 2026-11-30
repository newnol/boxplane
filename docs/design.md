# Boxplane — Đặc tả thiết kế

**Repo dự kiến** · `newnol/boxplane`  
**Ngày** · 30/11/2026  
**Trạng thái** · Bản thiết kế đang được chốt

## 1. Mục tiêu

Boxplane là nền tảng open source, tự host, để quản lý sandbox trên cloud và hạ tầng riêng từ cùng một dashboard và API. Người vận hành kết nối tài khoản provider, xem sandbox đang tồn tại, tạo sandbox từ cấu hình có thể tái sử dụng và kiểm soát tài nguyên theo project. Người dùng đầu tiên là cá nhân vận hành homelab hoặc nhóm nhỏ đang dùng nhiều provider.

**Quyết định đã chốt** · Inventory hiển thị cả sandbox tạo trực tiếp trên provider nếu tài khoản kết nối nhìn thấy chúng. Quyền chạy lệnh, đổi trạng thái và xóa chỉ áp dụng cho sandbox tạo qua Boxplane.

**MVP đề xuất** · OpenSandbox tự host và Docker Sandboxes Cloud. Một mẫu sandbox có version dùng được trên cả hai. Dashboard để kết nối provider, quản lý sandbox và theo dõi quota theo project. Custom Sandbox dùng adapter HTTPS tương thích với Differently. MVP có lịch tự mở và tự tắt khi rảnh cho backend đủ khả năng. Sau đó thêm Prized, Boxd và cân nhắc Docker Sandboxes local như một backend riêng.

Nhập sandbox ngoài vào quyền quản lý, di chuyển VM đang chạy giữa provider, tổng hợp hóa đơn chính thức và chọn cloud tự động nằm ngoài MVP. Một lỗi ở provider hoặc một lần mất kết nối giữa chừng phải giữ được dấu vết tài nguyên để người vận hành xử lý. Hệ thống phải tránh tạo sandbox trùng, chạy lại script khi kết quả lần trước còn chưa rõ và xóa tài nguyên ngoài quyền quản lý.

## 2. Cách xây dựng

| Phương án | Điểm đánh đổi |
| --- | --- |
| **Mở rộng Differently qua API và adapter HTTP** | Tái sử dụng API, scheduler, quota, policy chọn backend và cơ chế đối soát. Boxplane sở hữu dashboard, mẫu khởi tạo và inventory tài khoản. Có thêm service để triển khai và cần kiểm thử tương thích với bản Differently được pin. |
| **Fork Differently** | Có thể đưa mẫu khởi tạo và inventory vào cùng server. Chi phí phát sinh khi theo upstream và duy trì các thay đổi scheduler, quyền hoặc schema. |
| **Viết control plane riêng** | Chủ động toàn bộ API, vòng đời và mô hình quota. Cần xây lại điều phối, đối soát, hồi phục và cơ chế cô lập theo project. |

**Đề xuất** · Dùng API và giao thức adapter HTTP của Differently. Bắt đầu bằng một spike có backend thật để xác minh chọn đúng pool, idempotency, lifecycle và chạy command/file qua adapter. Chỉ cân nhắc fork nếu upstream API hoặc adapter contract thiếu khả năng thiết yếu và thay đổi đó phải nằm trong scheduler hoặc vòng đời của Differently. Pin bản upstream đã chạy thử vì repo đang ở giai đoạn pre-release. Differently công bố Apache-2.0 và có adapter OpenSandbox tích hợp sẵn. [Repo Differently](https://github.com/different-ai/differently) · [Adapter contract](https://github.com/different-ai/differently/blob/main/docs/adapters/specification.md)

## 3. Cấu trúc hệ thống

```mermaid
flowchart TD
    U["Dashboard và API client"] --> B["Boxplane API"]
    B --> D["Differently"]
    B --> I["Đồng bộ inventory"]
    B --> P["Postgres"]
    D --> O["OpenSandbox tự host"]
    D --> A["Docker Cloud adapter"]
    A --> C["Docker Sandboxes Cloud"]
    I --> O
    I --> C
```

- **Boxplane** quản lý kết nối provider, mẫu sandbox, quá trình setup và quyền truy cập từ dashboard. UI và client đi qua API Boxplane. Differently chỉ mở cho các service nội bộ. Mọi lệnh truy cập sandbox kiểm tra quyền project và quyền quản lý trên bản ghi Boxplane.
- **Differently** sở hữu trạng thái cấp phát, vòng đời và quota đồng thời của project được ánh xạ. Reconciler tiếp tục chỉ nhận danh sách tài nguyên thuộc installation của nó. Việc đồng bộ inventory toàn tài khoản dùng một luồng đọc riêng. [Adapter contract](https://github.com/different-ai/differently/blob/main/docs/adapters/specification.md)
- **Provider adapter** dịch request, trạng thái và lỗi sang giao thức chung. MVP có create, get, list, exec, file transfer và delete. Stop, start và các tính năng bổ sung chỉ bật khi adapter công bố và kiểm thử được. Terminal tương tác là khả năng riêng vì stream stdout/stderr chưa tương đương PTY. MVP yêu cầu chạy command có output và mở terminal tương tác trên cả OpenSandbox lẫn Docker Cloud. Spike cần xác nhận cách cung cấp PTY trên từng backend. [Adapter contract](https://github.com/different-ai/differently/blob/main/docs/adapters/specification.md)
- **Triển khai đề xuất** · Docker Compose cho Boxplane, Differently và adapter Docker Cloud. Hai service dùng cùng một Postgres instance với dữ liệu và quyền truy cập độc lập. OpenSandbox chạy trên host do người vận hành chọn. Secret provider chỉ có ở service cần dùng, với secret reference trong cấu hình. Docker Cloud sử dụng PAT có `sandbox:use` để đổi access token, sau đó dùng credential riêng có phạm vi sandbox cho thao tác exec và file. [Docker authentication](https://docs.docker.com/ai/sandboxes-api/authentication/)

## 4. Kết nối provider và quyền

1. Operator mở **Providers → Add provider**, thấy danh sách tích hợp và mục **Custom Sandbox**.
2. Với Docker Cloud, Operator nhập thông tin tài khoản và credential cần thiết. Với OpenSandbox tự host, Operator nhập endpoint và thông tin xác thực theo cấu hình của server.
3. Với **Custom Sandbox**, Operator nhập URL HTTPS và thông tin xác thực của adapter chạy bên ngoài Boxplane. Adapter phải tương thích phiên bản giao thức Differently được pin. OpenSandbox tự host có mục riêng trong danh sách.
4. **Test connection** kiểm tra xác thực, trạng thái kết nối và các khả năng cần thiết. Boxplane hiển thị các khả năng được adapter công bố trước khi Operator lưu kết nối và cấp quyền cho project. Các nút quản lý chỉ xuất hiện khi backend hỗ trợ thao tác tương ứng.
5. Operator có thể thêm nhiều kết nối, đổi credential qua dashboard và theo dõi trạng thái đồng bộ. Giá trị secret được lưu mã hóa và trường hiển thị chỉ cho biết đã cấu hình hay chưa.

Một tài khoản provider có thể được cấp cho nhiều project. Operator chọn project được dùng từng kết nối. Mỗi project có quota nội bộ riêng và cùng chia sẻ hạn mức tài khoản provider.

| Vai trò | Quyền |
| --- | --- |
| **Operator** | Cấu hình provider, đổi credential, cấp kết nối theo project, gán thành viên, đặt quota, phát hành template, xem inventory tài khoản và quản lý mọi sandbox do Boxplane tạo. |
| **Project Member** | Dùng kết nối được cấp để tạo sandbox từ template đã phát hành, xem quota project và quản lý sandbox do mình tạo trong project đó. |

Cài đặt cá nhân bắt đầu với một Operator và một project mặc định. Mọi thao tác đều kiểm tra quyền ở API. Cần xác minh trong spike cách thêm, ánh xạ pool và đổi credential từ dashboard qua Differently.

## 5. Inventory và quyền quản lý

| Nguồn | Hiển thị và quyền |
| --- | --- |
| **Tạo qua Boxplane** | Operator thấy mọi sandbox managed. Project Member thấy và quản lý sandbox do mình tạo trong project. |
| **Tạo trực tiếp trên provider** | Hiện ở inventory theo kết nối provider, chỉ người vận hành kết nối đó được xem trong MVP. Hàng dữ liệu chỉ đọc, không có quyền project hoặc thao tác thay đổi. |

Nhận diện một tài nguyên bằng `provider_connection_id + provider_resource_id`. Trạng thái managed cần bản ghi Boxplane đã liên kết với sandbox Differently và tài nguyên provider. Tên hiển thị hoặc label đứng riêng không cấp quyền. Nếu lần tạo bị timeout trước khi lưu được provider ID, bản ghi ở trạng thái đang đối soát. Chỉ coi tài nguyên là managed sau khi Differently hoặc adapter xác nhận liên kết.

Đồng bộ định kỳ và khi người vận hành yêu cầu. Mỗi lần lưu thời điểm đồng bộ thành công, trạng thái lỗi và trạng thái mới nhất của tài nguyên. Lỗi giữa các trang giữ kết quả lần đồng bộ hoàn chỉnh trước đó và đánh dấu dữ liệu cũ. Chỉ ghi nhận tài nguyên biến mất sau một lần đọc đầy đủ. Sandbox ngoài có thể góp vào mức sử dụng quan sát của tài khoản provider, còn quota project chỉ giữ chỗ cho sandbox managed.

## 6. Mẫu sandbox và script khởi tạo

Mỗi mẫu có tên và phiên bản bất biến. Một phiên bản lưu script, thời gian tối đa, yêu cầu môi trường và mapping image hoặc template theo backend. Một deployment đã tạo luôn giữ tham chiếu đến phiên bản gốc. Mẫu v1 ưu tiên shell, cấu hình qua dashboard hoặc repository và một script bootstrap chạy một lần cho mỗi sandbox mới.

```yaml
name: go-dev
version: v1
ttl: 60m
bootstrap:
  script: ./scripts/setup-go.sh
  timeout: 5m
  requiresSudo: false
backends:
  opensandbox:
    image: registry.example.com/go-dev:1
  docker-cloud:
    kit: shell
    size: small
```

Mẫu YAML mang tính minh họa. Schema và tên kit sẽ được chốt với adapter khi chạy thử. Khi phát hành phiên bản, Boxplane lưu nội dung script và checksum để lần chạy sau dùng đúng bản đã duyệt. Chỉ người có quyền sửa template được phát hành phiên bản.

1. Người dùng chọn project, phiên bản mẫu và backend. Boxplane xác thực quyền, kiểm tra mapping, khả năng backend và gửi yêu cầu cấp phát cho Differently với định danh ổn định.
2. Khi sandbox nhận lệnh được, worker chuyển script vào sandbox và chạy ở đó với timeout. UI hiển thị `Initializing` và log setup. API chỉ mở quyền exec thông thường khi setup thành công.
3. Exit code bằng 0 chuyển sang `Ready`. Lỗi xác định được chuyển sang `Setup failed`. Người có quyền có thể chạy lại trên cùng sandbox hoặc xóa nó. Script cần chịu được việc chạy lại sau khi đã làm xong một phần.
4. Nếu worker mất kết nối và chưa biết script đã kết thúc hay chưa, hiển thị `Setup unknown`. Đối soát kết quả từ provider hoặc dấu kết thúc của lần chạy trong sandbox trước khi cho retry. Tài nguyên vẫn chiếm slot cho đến khi ngừng chạy hoặc được xác nhận đã xóa.

Dùng giới hạn kích thước và thời hạn lưu log. Script dùng secret tham chiếu theo project khi được cấp quyền. Credential điều khiển provider nằm ngoài sandbox. Việc xóa sandbox và lưu log vẫn hoạt động khi bootstrap thất bại.

## 7. Quota, usage và chi phí

| Chỉ số | Nguồn và hành vi |
| --- | --- |
| **Quota nội bộ theo project** | Differently giữ slot đồng thời cho sandbox được nhận cấp phát và còn chạy, kể cả khi đang setup. MVP đặt thêm TTL. Nếu yêu cầu vượt slot, Boxplane báo hết quota hoặc hiển thị đang chờ theo chính sách project. |
| **Giới hạn tài khoản provider** | Hiển thị limit khi lấy được từ nguồn xác minh hoặc khi người vận hành nhập. Usage từ inventory ghi rõ phạm vi quan sát và lần đồng bộ. Limit mặc định của tài liệu không được trình bày như hạn mức thực của tài khoản. |
| **Credit của tài khoản cloud** | Hiển thị số dư khi provider cung cấp dữ liệu. Chặn khi dữ liệu hiện hành xác nhận hết credit và tài khoản không được phép tính phí tiếp, hoặc khi provider trả lỗi không đủ số dư. Nếu provider không cung cấp số dư, hiển thị `Chưa có dữ liệu`. |
| **Ngân sách tháng theo project** | Operator có thể đặt trần cho chi phí cloud thuộc project. Khi mức sử dụng ghi nhận đạt hoặc vượt trần, chặn các lần tạo và mở thêm sandbox cloud. Dashboard ghi rõ nguồn chi phí và đánh dấu nếu là ước tính. |

Quota nội bộ kiểm tra khi create và khi yêu cầu start hoặc resume làm sandbox chiếm thêm slot. Sau lỗi mạng, giữ chỗ cho tới khi xác định được kết quả. Provider vẫn có thể từ chối khi nhận yêu cầu. Hiển thị riêng lỗi hết quota, thiếu capacity, hết credit và xác thực hỏng nếu provider phân biệt chúng. Hiệu ứng stop/pause tới quota provider là dữ liệu riêng cho từng backend. Docker mô tả usage từ lệnh list là quan sát, còn Prized ghi rõ một số sandbox paused vẫn giữ quota compute. [Docker limits](https://docs.docker.com/ai/sandboxes-api/cookbook/work-within-the-limits/) · [Prized limits](https://prized.dev/docs/limits)

**Kiểm tra trước khi cấp phát cloud** · Áp dụng cùng một quy tắc cho create, start và resume, gồm thao tác trên dashboard, qua API và tự mở theo lịch. Trả lý do riêng `Provider hết credit` hoặc `Project chạm trần ngân sách`. Kết nối cloud khác vẫn chịu trần ngân sách project. Sandbox tự host tiếp tục chịu quota tài nguyên nội bộ theo cấu hình.

Nếu thiếu nguồn số dư, yêu cầu vẫn đi qua các kiểm tra quota và ngân sách khả dụng. Khi provider từ chối vì hết credit, Boxplane ghi nhận lỗi và tránh tự động gửi lại liên tục. Sau khi nạp tiền, kiểm tra lại số dư nếu có API hoặc để Operator thử kết nối lại bằng thao tác chủ động với một yêu cầu mới. Với ngân sách tháng, kiểm tra lại khi bước sang kỳ mới hoặc sau khi Operator điều chỉnh trần. Chỉ bật trần ngân sách cho phạm vi cloud có nguồn dữ liệu chi phí hoặc phương pháp ước tính đã cấu hình. Trần dùng dữ liệu quan sát được và có thể có độ trễ. Sandbox đang chạy tiếp tục theo chính sách vòng đời hiện có.

**TTL sandbox dùng một lần** · TTL là tùy chọn xóa tài nguyên, dành cho sandbox được cấu hình để xóa khi hết hạn. Tính từ lần đầu backend xác nhận sandbox có thể nhận lệnh, gồm thời gian bootstrap. Nếu backend áp hạn ngắn hơn, hiển thị hạn sớm hơn. Chỉ giải phóng slot sau khi xác nhận tài nguyên ngừng chạy hoặc đã bị xóa.

## 8. Lịch tự mở và tự tắt khi rảnh

- **Tự mở theo lịch** · Người có quyền quản lý sandbox đặt giờ, ngày lặp và múi giờ. Ví dụ mở lúc 08:00 các ngày trong tuần theo `Asia/Ho_Chi_Minh`. Nếu sandbox đang chạy thì lần kích hoạt đó đã đạt mục đích. Nếu hết quota tài nguyên, hiển thị lý do và đưa vào hàng đợi nếu project bật chế độ chờ. Nếu provider hết credit hoặc project chạm trần ngân sách, ghi lần tự mở là bị chặn và thông báo cho chủ sandbox. Việc chống kích hoạt trùng dùng định danh theo sandbox và thời điểm đã lên lịch.
- **Tự tắt do không hoạt động** · Mặc định 30 phút rảnh, báo trước 5 phút. Cả hai khoảng thời gian có thể chỉnh theo sandbox. Bộ đếm bắt đầu khi sandbox sẵn sàng hoặc sau lần hoạt động gần nhất. Cửa sổ báo trước nằm trong khoảng rảnh, nên với mặc định sẽ báo ở phút 25. Người dùng có thể chọn **Giữ sandbox hoạt động** từ thông báo.
- **Job được ưu tiên** · Nếu còn job, Boxplane tiếp tục cho sandbox chạy và thông báo lý do hoãn khi đến ngưỡng. Sau khi job kết thúc, bắt đầu lại thời gian rảnh đầy đủ. Job chờ hoặc chạy lâu có thể không xuất log, nên dựa vào trạng thái job thay vì lượng log. Terminal đang chờ nhập lệnh có thể tính là rảnh nếu đã xác định không còn job.
- **Khi không đủ thông tin** · Với phiên SSH, tiến trình nền hoặc adapter không cho biết tình trạng job, Boxplane bỏ qua lần tự tắt nếu chưa xác nhận được sandbox đang rảnh. Hiển thị lý do và hỗ trợ tuỳ chọn giữ sandbox hoạt động khi người dùng biết có tác vụ chạy ngoài Boxplane.
- **Giữ dữ liệu khi tự tắt** · Chỉ bật lịch tự mở và tự tắt trên backend hỗ trợ `stop/start` giữ đĩa hoặc `pause/resume`. Hiển thị chế độ tương ứng và kiểm tra lại trạng thái job ngay trước khi gửi lệnh. Lịch tự mở khôi phục sandbox đã có. Tự tắt do rảnh và TTL xóa sandbox dùng một lần là hai hành vi độc lập.

## 9. Terminal tương tác

Terminal trên trình duyệt là tiêu chí nghiệm thu MVP cho sandbox managed trên OpenSandbox và Docker Cloud, sau khi sandbox ở trạng thái `Ready`. Người dùng có thể nhập lệnh và xem output theo thời gian thực, dùng phím điều khiển như Ctrl+C, và đổi kích thước terminal. API kiểm tra quyền khi mở phiên. Operator có quyền trên mọi sandbox managed, còn Project Member chỉ mở được sandbox do mình tạo trong project.

Boxplane làm trung gian kết nối phiên PTY qua adapter phía server. Spike xác minh backend nào cung cấp được PTY và cách tích hợp với Differently. Với Custom Sandbox, UI chỉ hiện nút Terminal khi adapter hỗ trợ. Chế độ chạy lệnh và xem output vẫn dùng riêng. Đóng tab rồi mở lại tạo phiên mới. Khi mất mạng tạm thời và tab cũ còn mở, backend có capability reattach có thể giữ PTY trong cửa sổ đề xuất 120 giây. Kiểm tra lại quyền trước khi chuyển input. Khi thiếu capability hoặc hết hạn, UI yêu cầu mở phiên mới. [Hợp đồng backend, mục 7–8](implementation.md)

Hoạt động nhập liệu hoặc job đang chạy giữ sandbox hoạt động. Một terminal mở và chờ nhập không tự giữ sandbox chạy nếu Boxplane xác nhận không còn job. Nếu phiên đóng hoặc backend không báo đủ trạng thái để xác nhận job đã kết thúc, áp dụng quy tắc bỏ qua tự tắt ở mục 8.

## 10. Upload và download file

Tab **Files** trên dashboard cho phép duyệt workspace, tải file lên một thư mục và tải từng file xuống. MVP yêu cầu thao tác này trên OpenSandbox lẫn Docker Cloud. Người dùng xem được tiến độ, kết quả và thông báo lỗi. Khi trùng tên, Boxplane yêu cầu xác nhận trước khi ghi đè. Transfer thư mục hàng loạt và đồng bộ file tự động để sau MVP.

Chỉ sandbox managed ở trạng thái `Ready` mới mở tab Files. Operator có quyền trên mọi sandbox managed. Project Member chỉ truy cập được sandbox do mình tạo trong project. API kiểm tra quyền và giới hạn đường dẫn trong thư mục workspace được cấu hình cho sandbox, kể cả sau khi xử lý symlink. Credential của provider được giữ ở server.

Boxplane hiển thị giới hạn kích thước file áp dụng cho từng backend. Upload lỗi hoặc bị hủy phải dọn dữ liệu tạm và giữ nguyên file đích hiện có. Phiên truyền file đang hoạt động được tính là có hoạt động để sandbox không tự tắt giữa chừng.

## 11. Web preview

Trên trang chi tiết của sandbox managed ở trạng thái `Ready`, người dùng nhập port ứng dụng đang lắng nghe, ví dụ `3000`, rồi chọn **Mở preview**. Preview mở trong tab mới và báo rõ nếu app chưa lắng nghe hoặc backend chưa kết nối được. MVP yêu cầu preview HTTP trên OpenSandbox và Docker Cloud. Hỗ trợ WebSocket để phục vụ hot reload là hạng mục kiểm chứng trong spike.

Preview mặc định riêng tư. Operator có quyền mở preview trên mọi sandbox managed. Project Member chỉ mở được preview của sandbox do mình tạo trong project. Boxplane kiểm tra quyền khi mở preview và khi nhận traffic. Preview chỉ trỏ tới sandbox và port đã đăng ký, dùng origin riêng với dashboard và không chuyển cookie đăng nhập dashboard hoặc credential provider vào app. Nếu provider có URL preview riêng, URL đó phải giữ được phạm vi truy cập tương đương. Chia sẻ preview công khai để sau MVP.

Một yêu cầu HTTP hợp lệ từ người dùng đã xác thực được tính là hoạt động. Kết nối WebSocket đang mở hoặc heartbeat đơn thuần không tự đặt lại bộ đếm rảnh. Khi sandbox dừng hoặc bị xóa, preview báo trạng thái tương ứng. Việc mở link preview không tự khởi động lại sandbox.

## 12. Thông báo

Email và Telegram là hai kênh tùy chọn cho thông báo khi người dùng đã đóng dashboard. Operator cấu hình SMTP hoặc Telegram bot ở cấp hệ thống. Chủ sandbox chọn bật email, Telegram hoặc cả hai cho địa chỉ email hay chat đã liên kết và xác minh. Người dùng có thể gửi thông báo thử từ phần cài đặt.

| Sự kiện | Nội dung tối thiểu |
| --- | --- |
| Sắp tự tắt vì rảnh | Tên sandbox, thời điểm dự kiến tắt và link vào dashboard để chọn **Giữ sandbox hoạt động**. |
| Hoãn tự tắt vì job đang chạy | Tên sandbox và lý do tiếp tục chạy. Cùng một lần chạm ngưỡng chỉ gửi một thông báo cho mỗi kênh đã chọn. |
| Tự mở theo lịch chưa thực hiện được | Tên sandbox, mốc lịch, lý do như hết quota, hết credit, chạm trần ngân sách hoặc provider lỗi, và trạng thái đang chờ nếu có. Nếu cùng lần chạy chuyển từ đang chờ sang thất bại, gửi cập nhật kết quả. |

Dashboard lưu sự kiện ngay cả khi người dùng chưa bật kênh ngoài. Link dẫn về Boxplane và yêu cầu quyền hiện có trên sandbox trước khi thao tác. Nội dung gửi đi chỉ gồm thông tin cần để nhận diện sự kiện. Credential và output của job nằm trong hệ thống. Việc gửi được xử lý riêng khỏi tác vụ sandbox, có retry giới hạn khi kênh lỗi. Lỗi gửi hiển thị ở dashboard và lifecycle tiếp tục theo chính sách đã đặt.

## 13. Phạm vi nghiệm thu

| Tình huống | Kết quả quan sát được |
| --- | --- |
| Kết nối OpenSandbox và Docker Cloud, tạo `go-dev@v1` trên mỗi backend | Cả hai hiện cùng dashboard, log bootstrap xuất hiện, mỗi sandbox chỉ hiện Ready sau khi setup thành công và có thể chạy command kiểm tra. |
| Một sandbox tạo trực tiếp qua Docker Cloud đã tồn tại | Inventory hiện sandbox và trạng thái. API từ chối lệnh exec/delete qua Boxplane. Usage tài khoản quan sát được có tính sandbox đó. |
| Project đặt giới hạn 2, đã dùng đủ, gửi thêm yêu cầu | Không có sandbox thứ ba chạy. UI nêu rõ quota hoặc trạng thái chờ. Khi xác nhận giải phóng một slot, yêu cầu tiếp theo đủ điều kiện được cấp phát. |
| Provider tạo sandbox thành công nhưng lần gọi bị timeout | Retry cùng định danh và đối soát chỉ tìm ra một tài nguyên. UI giải thích trạng thái đang xác minh trong thời gian chưa có kết quả. |
| Setup lỗi hoặc inventory đồng bộ hụt trang | Sandbox không chuyển Ready khi setup lỗi. Inventory giữ bản đồng bộ đầy đủ trước đó, không ghi xóa tài nguyên dựa trên kết quả thiếu trang. |
| Thành viên gửi yêu cầu quản lý sandbox do người khác tạo | API từ chối, kể cả khi hai người thuộc cùng project. |
| Operator thêm provider trên dashboard | Kiểm tra kết nối, lưu credential và cấp quyền cho project. Thành viên ngoài project được cấp không dùng được kết nối. |
| Đến giờ tự mở và sandbox đang dừng | Boxplane gửi một yêu cầu resume/start theo quota hoặc hiển thị lý do chưa mở được. |
| Provider xác nhận không đủ credit, hoặc project đạt trần ngân sách | Boxplane chặn tạo và mở lại sandbox cloud, gồm lần tự mở theo lịch. Sandbox đang chạy tiếp tục theo chính sách vòng đời. UI và thông báo phân biệt hết credit với chạm trần ngân sách. |
| Terminal chờ nhập và không có job | Với cấu hình mặc định, Boxplane báo trước ở phút 25 và tắt ở phút 30, trừ khi có hoạt động mới hoặc người dùng giữ sandbox chạy. Sandbox giữ dữ liệu. |
| Mở terminal trên sandbox managed ở mỗi backend MVP | Người có quyền dùng shell tương tác, nhận output tức thì, gửi Ctrl+C và đổi kích thước terminal. API từ chối kết nối vào sandbox ngoài quyền quản lý. |
| Upload rồi download file từ dashboard trên mỗi backend MVP | Người có quyền tải lên và tải xuống được file có nội dung khớp. Upload bị ngắt giữ nguyên file đích nếu đã có. API từ chối truy cập ngoài workspace hoặc vào sandbox ngoài quyền quản lý. |
| Mở preview cho app nghe ở port 3000 trên mỗi backend MVP | Người có quyền mở app từ dashboard. Truy cập khi thiếu quyền bị từ chối. Khi app chưa lắng nghe hoặc sandbox đã dừng, preview báo lý do và không tự mở lại sandbox. |
| Sandbox còn job hoặc chưa xác định được trạng thái job | Boxplane giữ sandbox hoạt động và hiển thị lý do. |
| Dashboard đã đóng và chủ sandbox bật email hoặc Telegram | Cảnh báo sắp tự tắt và thông báo tự mở bị chặn đến các kênh đã chọn. Nếu kênh lỗi, sự kiện vẫn hiện trong dashboard và lifecycle tiếp tục theo cấu hình. |
| Vượt TTL hoặc xóa sandbox managed | Hệ thống ghi nhận vòng đời kết thúc và giải phóng slot khi trạng thái provider đã được xác nhận. |

## 14. Thứ tự kiểm chứng và quyết định còn mở

1. **Spike với Differently** · Pin phiên bản, chạy OpenSandbox thật và thử một Docker adapter ngoài. Trước khi mở rộng dashboard, xác minh truyền file, chạy lệnh, tạo idempotent qua cả API upstream lẫn adapter, đối soát theo installation, chọn pool cụ thể, cập nhật kết nối từ dashboard, hành vi quota khi stop/start, khả năng xác nhận sandbox rảnh, đường kết nối PTY và preview riêng tư theo port trên cả hai backend MVP. Kiểm tra thêm WebSocket cho hot reload.
2. **MVP từ đầu tới cuối** · Kết nối hai backend, tạo sandbox theo mẫu versioned, xem log, xem inventory, thực thi quota, mở terminal tương tác, upload và download file từ dashboard, mở web preview riêng tư, kiểm tra lịch tự mở, tự tắt khi rảnh và gửi thông báo qua kênh đã bật. Kiểm tra đường lỗi và đối soát theo bảng nghiệm thu.
3. **Mở rộng provider** · Thêm Prized để kiểm tra pause/resume và quota compute. Với Boxd, kiểm tra model máy dài hạn, hibernate và ràng buộc của SDK/API. Chọn thứ tự sau khi MVP chạy được. [Prized docs](https://prized.dev/docs) · [Boxd FAQ](https://boxd.sh/faq)

Người triển khai có thể quyết định framework UI, lịch polling và dạng API public sau spike. Các giả định cần kiểm chứng bằng live account gồm phạm vi inventory của từng kết nối, các kích cỡ khả dụng theo gói, và cách mở terminal tương tác an toàn qua hệ thống quyền hiện có.
