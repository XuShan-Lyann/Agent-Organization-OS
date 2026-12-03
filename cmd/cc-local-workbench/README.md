# Independent local workbench

This is the **human-only local installation** of the workbench, for personal manual records on Windows. It is separate from the authenticated production Command Center, not a replacement for it. It has its own SQLite file and only binds to `127.0.0.1`. It does not load `conf/app.conf`, start the OpenAgent server, register agent runtimes, or contact external services. Other processes on the same computer can access the loopback service, so it is intended for a trusted single-user PC, not a shared server.

From the repository root, with Go installed:

```powershell
go test ./cmd/cc-local-workbench
New-Item -ItemType Directory -Force data/local-workbench
go build -o data/local-workbench/OpenAgentLocal.exe ./cmd/cc-local-workbench
& .\data\local-workbench\OpenAgentLocal.exe
```

Open http://127.0.0.1:14001/command-center/app in a compatible browser. Use its app installation menu (or the in-page install button when offered). This requires a user confirmation in the browser. The browser-installed app needs the loopback server running each time; no record is saved for offline use by the application.

The executable and `data/local-workbench/workbench.db` stay in the project. Each record is stored in SQLite and survives stopping/restarting the server. Stop a foreground instance with Ctrl+C. The database is independent of the original application's MySQL or SQLite data. The original Command Center remains at the existing, separately configured server address.

On Windows, double-click `Start-OpenAgentLocal.cmd` at the repository root after building. Keep the resulting console open while visiting the app. The launcher sets the working directory to the repository root so the default `web/public` asset and database paths resolve correctly. The options `-port`, `-data`, and `-assets` allow explicit local paths when necessary. There is no external-network binding option or automatic startup registration.
