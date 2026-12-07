(function () {
  const prefix = document.body.dataset.prefix || "";
  const offline = document.getElementById("server-offline");
  const closeForm = document.getElementById("close-form");
  const serverState = document.getElementById("server-state");
  const queryForm = document.getElementById("query-form");
  const queryEditor = document.getElementById("query-sql");

  function setServerState(online) {
    if (serverState) {
      serverState.dataset.state = online ? "online" : "offline";
      serverState.querySelector(".server-label").textContent = online ? "在线" : "离线";
    }
    if (offline) offline.hidden = online;
  }

  async function ping() {
    try {
      const r = await fetch(prefix + "/api/ping", { cache: "no-store" });
      if (!r.ok) throw new Error("ping " + r.status);
      const body = await r.json();
      if (!body.ok) throw new Error("ping failed");
      setServerState(true);
    } catch (e) {
      setServerState(false);
    }
  }

  if (closeForm) {
    closeForm.addEventListener("submit", async function (ev) {
      ev.preventDefault();
      if (!confirm("关闭 nss-nemo web？")) return;
      try {
        await fetch(prefix + "/api/shutdown", { method: "POST" });
        setServerState(false);
      } catch (e) {
        setServerState(false);
      }
    });
  }

  if (queryForm && queryEditor) {
    queryEditor.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter" && (ev.ctrlKey || ev.metaKey)) {
        ev.preventDefault();
        if (typeof queryForm.requestSubmit === "function") {
          queryForm.requestSubmit();
        } else {
          queryForm.submit();
        }
      }
    });
  }

  ping();
  setInterval(ping, 5000);
})();
