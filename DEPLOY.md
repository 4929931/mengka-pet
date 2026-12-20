# mengka-pet 部署说明

此包包含后端 mengka-pet 和前端 mengka-pet-frontend。萌卡节点需自行配置，包内不附带任何账号、数据库或节点密钥。

Windows：先运行 mengka-pet.exe，首次按提示配置监听端口、管理员账号和密码；再运行 mengka-pet-frontend.exe。默认前端地址 http://127.0.0.1:5173，前端默认连接后端 http://127.0.0.1:2345。后端端口若自行修改，请同步设置 BACKEND_URL。

Linux：先执行 chmod +x mengka-pet mengka-pet-frontend，再分别启动两个程序。首次启动后端按提示完成初始化。服务器访问需设置 FRONTEND_HOST=0.0.0.0，并在防火墙放行前端端口；后端可保留在 127.0.0.1。

可用环境变量：BACKEND_HOST、BACKEND_PORT、FRONTEND_HOST、FRONTEND_PORT、BACKEND_URL、DATABASE_PATH、ADMIN_USERNAME、ADMIN_PASSWORD。管理员环境变量仅用于首次初始化。正式使用请设置自己的强密码。

首次启动会创建 ./data/qq-pet.db 并保存后续配置。升级前备份自己的 data 目录，切勿公开数据库或节点凭据。启动时保持工作目录为程序所在目录。

本次加入：圣诞活动领取今日元气、分享元气和全部已达成阶段奖励；雇佣 PK 支持选好友、手动执行、每好友每日分别计数、目标达到三次或挑战失败后换人、连续三次失败停止，并记录服务端上限原因。活动有效期及资格由服务端判定。

验证：后端单元及接口测试、前端类型检查和生产构建、Windows 双服务隔离启动检查。未连接真实账号验证；Linux 为交叉编译，未在 Linux 主机运行。
