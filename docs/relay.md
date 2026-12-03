# Boxplane — Ai vận hành relay?

**Quyết định kiến trúc đã chốt** · Dùng một triển khai relay chung trong mã nguồn và đóng gói relay cùng Boxplane. Đơn vị vận hành mỗi control plane chịu trách nhiệm cho relay của phiên bản đó. Người dùng chọn nơi đặt workload độc lập với nơi đặt control plane.

| Cách dùng | Control plane và relay | Nơi chạy sandbox | Người dùng cần làm |
| --- | --- | --- | --- |
| Boxplane Cloud + homelab | Boxplane vận hành | Host của khách hàng | Lấy lệnh ghép nối từ dashboard và cài một agent trên host |
| Boxplane Cloud + cloud provider | Boxplane vận hành | Tài khoản provider đã kết nối | Cấu hình provider. Adapter dùng API trực tiếp nếu endpoint truy cập được |
| Boxplane Self-hosted | Operator của khách hàng vận hành cả hai, cùng bản cài | LAN, host từ xa hoặc cloud provider | Chọn kết nối trực tiếp hoặc thêm agent cho host nằm sau NAT |

## Phát hành Boxplane Cloud

**Đã chốt** · Boxplane Cloud mở private beta theo lời mời. Operator gửi lời mời cho người tham gia. Việc tạo tenant Cloud đầu tiên yêu cầu lời mời hợp lệ. Chính sách này áp dụng riêng cho dịch vụ SaaS.

**Nghiệm thu** · Người được mời có thể tạo tenant rồi kết nối provider hoặc host của mình. Kiểm tra cả giao diện và API khi người dùng chưa được mời: hệ thống từ chối tạo tenant Cloud. Cài bản self-hosted và hoàn tất khởi tạo Operator cục bộ độc lập với dịch vụ mời của Cloud.

## Tài khoản compute cho SaaS MVP

**Lựa chọn cho MVP** · Mỗi tenant dùng tài khoản provider hoặc host của mình. Khách thanh toán compute trực tiếp cho provider. Boxplane chịu chi phí vận hành control plane và relay của SaaS. Phần usage của dashboard hiển thị hai nguồn riêng: mức dùng compute của provider và lưu lượng relay do Boxplane đo. Giá bán và hạn mức thương mại chờ dữ liệu pilot.

Credential gắn với tenant và kết nối cụ thể. Nếu provider từ chối vì hết credit, Boxplane chặn yêu cầu tạo hoặc mở sandbox trên kết nối đó và hiển thị lý do. Các thao tác đồng bộ, xem inventory và thu hồi tài nguyên vẫn phải khả dụng trong phạm vi quyền provider cho phép.

## Ghép nối và định tuyến

Dashboard của từng installation sinh lệnh ghép nối chứa endpoint của chính installation đó và mã dùng một lần, có hạn. Agent xác minh endpoint, đổi mã lấy danh tính riêng cho host, rồi mở kết nối outbound qua cổng 443. Control plane lưu ánh xạ installation, tenant, host và project. Khi người dùng chọn một sandbox, backend kiểm tra quyền theo actor, sandbox và thao tác trước khi định tuyến tới host. Một agent có thể phục vụ nhiều sandbox. Thu hồi một host phải chặn cả lần ghép nối lại bằng danh tính cũ.

Với self-hosted trong cùng LAN, endpoint nội bộ là đủ nếu agent truy cập được. Với host từ xa, Operator cung cấp endpoint HTTPS mà host truy cập được qua Internet hoặc VPN. Mất liên lạc với Boxplane Cloud không được làm gián đoạn bản self-hosted độc lập.

## Ranh giới tin cậy của SaaS

Mặc định MVP xem relay và control plane là thành phần tin cậy của nhà vận hành. Kiểm tra trong PoC điểm kết thúc TLS và khả năng nhìn thấy payload trên từng đường PTY, Files và Preview. Tài liệu sản phẩm phải mô tả đúng kết quả trước khi ra mắt. Cam kết mã hóa đầu cuối trước chính nhà vận hành sẽ cần thiết kế khóa và phiên riêng. Audit ghi tenant, host, sandbox, actor, action, thời gian và số byte; không thu nội dung terminal, file hoặc credential vào log mặc định.

## Chi phí và sự cố

Boxplane Cloud chịu chi phí compute và lưu lượng chạy qua relay của SaaS. Với self-hosted, chi phí thuộc hạ tầng Operator chọn. Đo byte theo chiều truyền, loại traffic và tenant, số stream đang mở, thời gian mở PTY và độ trễ phím khi đồng thời truyền file. Dùng kết quả pilot để quyết định quota và cách tính phí. Chi phí relay được theo dõi riêng với credit compute của provider.

Khi relay mất kết nối, đánh dấu host Offline, kèm mốc quan sát cuối. Giữ job đang chạy theo vòng đời backend. Khi agent quay lại, xác thực lại, áp dụng quyền hiện hành và đối soát các operation chưa rõ kết quả. Chỉ chuyển input sau khi quyền đã được xác nhận. Reattach chỉ áp dụng khi tab cũ mất mạng tạm thời và host đã chứng minh giữ đúng PTY. Cửa sổ đề xuất là 120 giây. Agent áp dụng thu hồi trước khi nhận input mới. Đóng tab rồi mở lại tạo phiên mới. [Hợp đồng backend, mục 7–8](implementation.md)

## Điều kiện nghiệm thu PoC

1. Host sau NAT đăng ký chỉ bằng kết nối outbound. Từ dashboard SaaS mở được terminal, tải file và dùng private preview đúng sandbox.
2. Dựng một bản self-hosted với endpoint riêng, tắt truy cập tới Boxplane Cloud và chạy lại cùng hành trình qua relay của installation đó.
3. Hai tenant có resource cùng tên. Session của tenant A chỉ tới đúng host và sandbox thuộc A. Thu hồi quyền rồi reconnect phải từ chối vé cũ.
4. Ngắt relay khi có job im lặng đang chạy. Kiểm tra kết quả trực tiếp trên host, số PTY sau reconnect và quyền của phiên trước khi tiếp nhận input.
5. Upload file đồng thời với PTY rồi ghi byte theo tenant và p95 độ trễ phím. Nếu chạy nhiều replica, xác minh request tới đúng replica đang giữ kết nối hoặc thất bại có lý do rõ ràng.

Chọn Rancher remotedialer cho PoC đầu tiên. Lựa chọn thư viện production, hạn mức băng thông và cam kết phục hồi phiên chờ kết quả đo. [Ma trận relay](relay-matrix.md)
