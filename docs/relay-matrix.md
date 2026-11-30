# Boxplane · Ma trận tính năng và bảo mật của relay
30/11/2026 · Đánh giá thiết kế từ tài liệu và mã nguồn upstream. Chưa đo hiệu năng hoặc kiểm thử độc lập.

Phạm vi là một control plane quản lý nhiều host do người dùng tự vận hành. Một host có thể chứa nhiều sandbox. “Tự làm” chỉ phần Boxplane phải cung cấp khi dùng thành phần nêu trong bảng. “Chưa rõ” là nguồn được dẫn chưa đủ để kết luận. Cơ chế của một sản phẩm hoàn chỉnh không tự động có trong thư viện relay của nó.

## 1. Ma trận tính năng

| Lựa chọn | Kết nối từ host sau NAT | Terminal và khôi phục shell | Logs / HTTP preview | Nhiều replica hoặc đường trực tiếp | Vai trò phù hợp |
|---|---|---|---|---|---|
| Rancher remotedialer [1] | Agent mở WebSocket | Tự làm PTY và reattach | Tunnel chở TCP; tự làm API logs và reverse proxy preview | Rancher theo dõi session ở các peer | Nhúng vào agent Go |
| Paseo [2] | Daemon và client cùng kết nối ra relay | Daemon quản lý coding agent; cần test reattach đúng PTY của sandbox | Giao thức Paseo; preview Boxplane cần tích hợp | Relay chuyển WebSocket upgrade tới node giữ route; có test reconnect đồng thời | Relay E2EE giữa client và daemon |
| Orca ADE [3] | SSH hoặc Remote Server qua đường mạng đã có; có plugin Cloudflare cho mobile | Host giữ PTY và trạng thái workspace, client gắn lại | Terminal, file và browser trong ADE; cần adapter cho API Boxplane | Chưa xác nhận routing nhiều replica cho control plane riêng | Tham khảo quản lý phiên |
| GitLab KAS / tunnel [4] | Agent mở kênh gRPC hai chiều | Stream chở RPC; tự làm PTY | Logs qua RPC; thiết kế thêm proxy HTTP/WebSocket | Định tuyến tới agent, nhiều stream trên kênh | Control plane dùng protobuf |
| Coder [5] | Workspace daemon kết nối ra ngoài | Có web terminal và SSH; kiểm tra resume theo loại phiên | Có workspace apps và port forwarding; logs Boxplane cần adapter | P2P khi khả dụng, DERP dự phòng; đường đi phụ thuộc client | IDE / SSH và preview thường xuyên |
| Portainer Edge [6] | Poll ra ngoài, mở tunnel khi được yêu cầu | Quản lý tương tác qua tunnel; chưa rõ giữ đúng PTY khi đứt mạng | Tunnel cho quản lý môi trường; preview cần tích hợp | Có độ trễ chờ poll khi host idle; chưa đánh giá HA | Nhiều host hiếm khi truy cập |
| frp STCP [7] | frpc trên host và visitor phía truy cập | Chuyển TCP tới dịch vụ terminal; dịch vụ giữ PTY | Chuyển tiếp dịch vụ TCP đã cấu hình | STCP đi qua server; XTCP là chế độ khác | Mốc đối chứng cho PoC |
| Grafana PDC [8] | Agent mở SSH tunnel ra ngoài | Đích gốc là datasource; tự làm terminal | Kết nối tới host/port của datasource; tự làm giao diện | Phía dịch vụ thuộc Grafana Cloud; phần OSS được xác nhận là agent | Tham khảo giới hạn đích trên host |

## 2. Ma trận bảo mật

“Relay đọc được nội dung?” xét trường hợp máy trung chuyển bị kiểm soát trong khi client và host vẫn tin cậy. TLS tới gateway bảo vệ chặng truyền; bảo vệ nội dung khỏi chính gateway phụ thuộc điểm kết thúc mã hóa. Quyền theo sandbox gồm cả tenant, tài nguyên và thao tác.

| Lựa chọn | Danh tính / cấp quyền kết nối | Relay đọc được nội dung? | Kiểm soát đích và quyền theo sandbox | Thu hồi giữa phiên |
|---|---|---|---|---|
| Rancher [1] | Server có callback xác thực; Boxplane cấp danh tính cho từng host | Có thể nếu chỉ dùng WSS kết thúc tại relay; có thể bọc giao thức đầu cuối | Agent có ConnectAuthorizer kiểm tra proto/address; Boxplane kiểm tra tenant, sandbox, action | Boxplane phải đóng stream đang mở và chặn reconnect |
| Paseo [2] | Pairing link/QR gắn khóa daemon; có thể thêm mật khẩu daemon | Theo thiết kế, relay chỉ thấy metadata. Noise chống replay; chế độ NaCl cũ thiếu bảo vệ replay | Pairing xác lập kết nối tới daemon; quyền theo sandbox phải thực thi tại daemon | Chưa xác nhận thu hồi riêng một thiết bị và cắt mọi stream của thiết bị |
| Orca [3] | Remote Server cấp grant cho từng client | Phụ thuộc chế độ và điểm cuối; chưa xác minh chung cho SSH, Remote Server và plugin | Grant vào server; bộ lọc ẩn workspace trên UI chưa chứng minh cách ly tenant | Remote Server ngắt ngay client dùng grant bị thu hồi |
| GitLab [4] | Agent đăng ký với GitLab; khi nhúng tunnel cần nối vào identity Boxplane | KAS là đầu cuối RPC; muốn giữ bí mật trước KAS cần mã hóa payload riêng | Route đến agent; Boxplane phải kiểm tra quyền ở từng RPC | Chưa xác nhận hủy tức thì stream hiện tại khi rút quyền Boxplane |
| Coder [5] | Agent token và danh tính user trong nền tảng Coder | DERP chuyển gói WireGuard đã mã hóa; với web terminal phải xác định proxy/control plane nào là endpoint | Nền tảng quản lý workspace; cần ánh xạ workspace sang sandbox và kiểm quyền preview | Cần test riêng SSH, web terminal, preview khi thu hồi quyền |
| Portainer [6] | Edge key, Edge ID, fingerprint; credential tunnel giới hạn phiên/cổng | Tunnel kết thúc tại Portainer; server quản lý là thành phần tin cậy | Cổng tunnel bị giới hạn; quyền Docker của agent và quyền theo sandbox cần đánh giá riêng | Có credential theo phiên; chưa xác nhận cắt mọi stream khi user mất quyền |
| frp STCP [7] | Visitor dùng shared secret của proxy; tách secret theo dịch vụ | Chưa xác nhận STCP tự cung cấp E2EE chống frps; có thể dùng TLS/SSH tới ứng dụng đích | Local service cấu hình trên host; tự làm quyền từng user và sandbox | Chưa xác nhận đổi secret sẽ cắt kết nối đã mở |
| Grafana PDC [8] | Agent kết nối tới dịch vụ PDC qua SSH | SSH kết thúc ở dịch vụ PDC; TLS của datasource có thể bảo vệ nội dung tới datasource | PermitRemoteOpen giới hạn đích ngay trên agent; mặc định cho phép các host/port agent tới được | Chủ host có thể dừng agent; quyền từng phiên Boxplane phải tự làm |

## 3. Quyết định và phép thử
Ưu tiên Rancher nếu backend cần API, terminal và HTTP preview qua một agent Go. Ưu tiên thử Paseo nếu relay phải không đọc được terminal. Orca là đối chứng cho phục hồi PTY và thu hồi grant giữa phiên. Chưa xác nhận lựa chọn nào cung cấp trọn bộ quyền đa tenant của Boxplane ngay khi nhúng.

| Kiểm chứng | Tiêu chí đạt |
|---|---|
| Cách ly tenant | A biết ID của B vẫn bị từ chối với terminal, logs và preview trên cùng host. |
| Giới hạn đích | Qua API hợp lệ, client chỉ chọn được sandbox và dịch vụ đã cấp quyền. Agent từ chối đích LAN hoặc socket quản trị ngoài danh sách. |
| Thu hồi | Thu hồi A khi đang gõ và mở preview. Stream A ngừng truyền, vé cũ không reconnect được, B vẫn làm việc. Đo khoảng trễ thu hồi. |
| Reconnect | Đổi mạng nhiều lần, kiểm tra shell PID, số PTY, input gửi trùng và output bị mất. |
| Failover | Agent ở replica A, request vào B vẫn đến đúng host. Dừng A rồi kiểm tra quyền và session sau khi agent đăng ký lại. |
| Quyền riêng tư | Với chế độ cam kết E2EE, xác định thành phần giữ khóa; xác minh relay chỉ quan sát được metadata và từ chối hạ cấp sang chế độ yếu hơn theo cấu hình đã chọn. |
| Audit | Gắn được sự kiện cấp quyền, mở/đóng và thu hồi với user, host, sandbox, action và session ID; kiểm tra log không chứa token, phím gõ hoặc nội dung terminal. |

## Nguồn upstream
1. Rancher — [giao thức](https://github.com/rancher/remotedialer), [Go API](https://pkg.go.dev/github.com/rancher/remotedialer), [định tuyến giữa Rancher pod](https://support.scc.suse.com/s/kb/How-the-Rancher-pods-communicate-and-serve-requests?language=en_US).
2. Paseo — [security và chế độ legacy](https://paseo.sh/docs/security), [kiến trúc và CI của relay](https://github.com/getpaseo/paseo-relay).
3. Orca — [Remote Server, pairing và thu hồi](https://orca.dev/docs/remote-servers), [SSH relay giữ PTY](https://github.com/stablyai/orca/blob/main/src/main/ssh/ssh-relay-deploy.ts), [plugin Cloudflare](https://orca.dev/plugins/truongthanhquan/orca-cloudflare-relay-plugin).
4. GitLab — [agent và stream](https://docs.gitlab.com/user/clusters/agent/), [tunnel](https://gitlab.com/gitlab-org/cluster-integration/tunnel).
5. Coder — [kiến trúc](https://github.com/coder/coder/blob/main/.claude/docs/ARCHITECTURE.md), [networking](https://coder.com/docs/admin/networking/), [workspace proxy](https://coder.com/docs/admin/networking/workspace-proxies).
6. Portainer — [agent, Edge key, polling và credential](https://github.com/portainer/agent).
7. frp — [STCP](https://gofrp.org/en/docs/features/stcp-sudp/), [visitor config](https://gofrp.org/en/docs/reference/visitor/).
8. Grafana — [security](https://grafana.com/docs/grafana-cloud/observe-and-act/connect-externally-hosted/private-data-source-connect/scalability-and-security/), [giới hạn host/port](https://grafana.com/docs/grafana-cloud/observe-and-act/connect-externally-hosted/private-data-source-connect/configure-pdc/).
