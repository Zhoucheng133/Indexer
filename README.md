# Indexer 个人导航台

从项目根目录运行以下命令。需要 Go 1.26、可供 CGO 使用的 C 编译器和 Bun。

```sh
git submodule update --init
(cd frontend && bun install && bun run build)
go run .
```

打开 <http://localhost:3000>。首次使用时创建唯一账户，以后使用该账户登录。账户、会话和网站收藏保存在 `db/indexer.sqlite`。默认仅监听本机，可通过环境变量 `LISTEN_ADDR` 指定服务地址。

开发前端时，保持 Go 服务运行，在 `frontend` 目录执行 `bun run dev`。Vite 会将 `/api` 代理到本机的 3000 端口。

网站图标可在添加或编辑网站时上传，保存在 `db/icons/`。

设备面板每秒刷新 CPU、内存、数据库所在磁盘的使用率，以及活动非回环网络接口的合计上传和下载速率。点击设备状态面板可查看 CPU、内存和网络最近一分钟的趋势和逐秒记录，上行与下行共用一张图。采样保存在服务内存中，重启后重新累计。主题默认跟随系统，手动选择的主题保存在当前浏览器中。

## Docker 部署

```sh
docker run -d --name indexer \
  --restart unless-stopped \
  --network host \
  -e LISTEN_ADDR=0.0.0.0:3000 \
  -v /opt/indexer/db:/app/db \
  -v /home:/app/data \
  zhouc1230/indexer:latest
```

在局域网内打开 `http://宿主机IP:3000`，首次访问时创建账户。host 网络模式会忽略 `-p` 端口映射，修改端口请调整 `LISTEN_ADDR`。

- `/opt/indexer/db` 保存数据库和网站图标。将它放在文件管理目录之外，可避免通过网页误删数据库。
- `/home` 是网页文件管理器的根目录。若只需管理部分文件，请将它换成对应的子目录。

## 本地文件

运行二进制前先进入部署目录。服务会创建 `data/` 和 `db/`，从 `frontend/dist/` 读取前端，并在启动时打开 `./data/` 作为文件管理根目录。文件接口沿用导航台的登录会话。符号链接和以 `.indexer-upload-` 开头的临时项目不可见。

- 可以切换列表和网格，按名称、大小或修改时间排序。网格按需显示图片、PDF 首页、文本和代码片段、视频画面及媒体时长。无法预览时显示类型图标。
- 搜索和类型筛选只作用于当前目录。点号开头的项目默认显示。更改筛选会清空选择，全选只勾选可见项目。下载整个文件夹时仍包含被筛选掉的项目。
- 支持预览图片、音视频、PDF 和常见 UTF-8 文本或代码文件。文本最多显示前 1 MiB，HTML 按纯文本显示。
- 支持拖放上传、取消上传、批量下载 ZIP 和批量删除。复制或移动后可撤销最近一次操作。同目录复制自动生成副本名，跨目录遇到同名项目会提示冲突。

网格通过 `/api/files/thumbnail` 获取缩略图。服务端将 JPEG、PNG、GIF、BMP、WebP 等图片等比缩放至最长边 360 像素，超过 3200 万像素时跳过解码。SVG、AVIF 和 ICO 由浏览器直接显示。网格文本最多读取前 1 KiB。PDF 和媒体复用支持分段读取的 `/api/files/preview` 接口。

## 开发与测试

后端文件路由和文件操作位于 `internal/files/`。前端由 `frontend/src/components/LocalFiles.vue` 组合界面，目录浏览、多选、菜单、拖放、上传和传输逻辑位于 `frontend/src/files/`。前端是独立的 Git 子模块。

```sh
go test ./...
(cd frontend && bun test && bun run build)
```
