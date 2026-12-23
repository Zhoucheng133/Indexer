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
