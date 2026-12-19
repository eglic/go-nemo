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
      if (body.code !== "OK" || !body.data || body.data.ok !== true) throw new Error("ping failed");
      setServerState(true);
    } catch (e) {
      setServerState(false);
    }
  }

  if (closeForm) {
    closeForm.addEventListener("submit", async function (ev) {
      ev.preventDefault();
      const product = document.body.dataset.product || "nemo";
      if (!confirm("关闭 " + product + " web？")) return;
      try {
        const r = await fetch(prefix + "/api/shutdown", { method: "POST" });
        if (!r.ok) throw new Error("shutdown " + r.status);
        const body = await r.json();
        if (body.code !== "OK" || !body.data || body.data.ok !== true) {
          window.alert("关闭服务失败");
          return;
        }
        setServerState(false);
      } catch (e) {
        setServerState(false);
      }
    });
  }


  const SQL_KEYWORDS = new Set(("SELECT SHOW DESCRIBE DESC FROM WHERE JOIN LEFT RIGHT INNER OUTER FULL CROSS ON GROUP BY ORDER HAVING LIMIT OFFSET INSERT INTO VALUES UPDATE SET DELETE CREATE TABLE JSON INDEX VIEW SCHEMA DROP ALTER ADD COLUMN RENAME PRIMARY KEY UNIQUE NOT NULL DEFAULT CHECK REFERENCES ENUM SEQUENCE TYPE AS AND OR IN IS LIKE BETWEEN CASE WHEN THEN ELSE END CAST DISTINCT UNION ALL INTERSECT EXCEPT WITH RECURSIVE ASC DESC NULLS FIRST LAST EXISTS RETURNING CONFLICT DO NOTHING PROTOTYPE ALLOW EXTRA REQUIRED OBJECT ARRAY LOWER UPPER VACUUM CHECKPOINT ANALYZE BEGIN COMMIT ROLLBACK SAVEPOINT RELEASE TRUNCATE IF TRUE FALSE POINT COMMENT MODIFY TO USING OVER PARTITION ROWS RANGE PRECEDING FOLLOWING CURRENT ROW UNBOUNDED").split(" "));
  function esc(s) {
    return s.replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }
  function highlightSQL(text) {
    if (!text) return "";
    const re = /(--[^\n]*|\/\*[\s\S]*?\*\/|'(?:''|[^'])*'|"(?:[^"]|"")*"|`[^`]*`|\b\d+(?:\.\d+)?\b|\?|@@?[A-Za-z_][\w]*|[A-Za-z_][\w$]*)/g;
    let out = "", last = 0, m;
    while ((m = re.exec(text)) !== null) {
      out += esc(text.slice(last, m.index));
      const tok = m[0];
      let cls = "";
      if (tok.startsWith("--") || tok.startsWith("/*")) cls = "sql-comment";
      else if (tok[0] === "'" || tok[0] === '"' || tok[0] === "`") cls = "sql-str";
      else if (/^\d/.test(tok)) cls = "sql-num";
      else if (tok === "?") cls = "sql-param";
      else if (tok.startsWith("@")) cls = "sql-param";
      else if (SQL_KEYWORDS.has(tok.toUpperCase())) cls = "sql-kw";
      out += cls ? '<span class="' + cls + '">' + esc(tok) + "</span>" : esc(tok);
      last = m.index + tok.length;
    }
    out += esc(text.slice(last));
    return out;
  }
  const editorShell = queryEditor ? queryEditor.closest(".editor-shell") : null;
  const highlightPre = document.getElementById("query-highlight");
  const highlightCode = highlightPre ? highlightPre.querySelector("code") : null;
  function paintSQL() {
    if (!editorShell || !highlightCode || !queryEditor) return;
    highlightCode.innerHTML = highlightSQL(queryEditor.value);
    editorShell.classList.add("is-highlighted");
    syncSQLScroll();
  }
  function syncSQLScroll() {
    if (!highlightPre || !queryEditor) return;
    highlightPre.scrollTop = queryEditor.scrollTop;
    highlightPre.scrollLeft = queryEditor.scrollLeft;
  }
  if (queryEditor) {
    queryEditor.addEventListener("input", paintSQL);
    queryEditor.addEventListener("scroll", syncSQLScroll);
    paintSQL();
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

  // JSON 单元格：把 `{...}` / `[...]` 文本折叠成可展开的 pretty 视图。
  function prettyJSON(text) {
    try {
      return JSON.stringify(JSON.parse(text), null, 2);
    } catch (e) {
      return null;
    }
  }
  function enhanceJSONCells() {
    document.querySelectorAll("table.data-table td").forEach(function (td) {
      if (td.querySelector("details")) return;
      const text = td.textContent.trim();
      if (!text.startsWith("{") && !text.startsWith("[")) return;
      const pretty = prettyJSON(text);
      if (pretty === null) return;
      td.textContent = "";
      const details = document.createElement("details");
      details.className = "json-cell";
      const summary = document.createElement("summary");
      summary.textContent = text.length > 64 ? text.slice(0, 64) + "…" : text;
      const pre = document.createElement("pre");
      pre.textContent = pretty;
      details.appendChild(summary);
      details.appendChild(pre);
      td.appendChild(details);
    });
  }
  enhanceJSONCells();

  ping();
  setInterval(ping, 5000);
})();
