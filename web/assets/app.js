(function () {
  const prefix = document.body.dataset.prefix || "";
  const offline = document.getElementById("server-offline");
  const closeForm = document.getElementById("close-form");

  async function ping() {
    try {
      const r = await fetch(prefix + "/api/ping", { cache: "no-store" });
      if (!r.ok) throw new Error("ping " + r.status);
      const body = await r.json();
      if (!body.ok) throw new Error("ping failed");
    } catch (e) {
      if (offline) offline.hidden = false;
    }
  }

  if (closeForm) {
    closeForm.addEventListener("submit", async function (ev) {
      ev.preventDefault();
      if (!confirm("关闭 nss-nemo web？")) return;
      try {
        await fetch(prefix + "/api/shutdown", { method: "POST" });
        if (offline) offline.hidden = false;
      } catch (e) {
        if (offline) offline.hidden = false;
      }
    });
  }

  ping();
  setInterval(ping, 5000);
})();
