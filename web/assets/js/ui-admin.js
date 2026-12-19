// SPDX-License-Identifier: MIT
// Front-end wiring for the nemo Web console management pages. Every write goes
// through /api/op/* with Content-Type: application/json and a result envelope.
(function () {
    "use strict";

    const prefix = (document.body && document.body.dataset.prefix) || "";

    async function api(path, body) {
        const response = await fetch(prefix + path, {
            method: "POST",
            credentials: "same-origin",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(body || {})
        });
        if (!response.ok) {
            throw new Error("HTTP " + response.status);
        }
        const payload = await response.json().catch(function () {
            throw new Error("响应不是合法 JSON");
        });
        if (payload.code !== "OK") {
            throw new Error(payload.text || payload.code || "请求失败");
        }
        return payload.data || {};
    }

    function field(form, name) {
        const el = form.elements[name];
        return el ? String(el.value || "").trim() : "";
    }

    function checked(form, name) {
        const el = form.elements[name];
        return !!(el && el.checked);
    }

    function optional(target, key, value) {
        if (value !== "") {
            target[key] = value;
        }
    }

    function escapeHTML(value) {
        return String(value == null ? "" : value)
            .replace(/&/g, "&amp;")
            .replace(/</g, "&lt;")
            .replace(/>/g, "&gt;")
            .replace(/"/g, "&quot;")
            .replace(/'/g, "&#39;");
    }

    // <template> children live in template.content, not on the element itself.
    // Query through the content fragment when given a template node.
    function templateRoot(node) {
        return node && node.content ? node.content : node;
    }

    function showFormError(form, message) {
        if (!form) {
            return;
        }
        const box = form.querySelector("[data-form-error]");
        if (!box) {
            return;
        }
        box.textContent = message;
        box.hidden = false;
    }

    function clearFormError(form) {
        if (!form) {
            return;
        }
        const box = form.querySelector("[data-form-error]");
        if (box) {
            box.textContent = "";
            box.hidden = true;
        }
    }

    function reportError(form, err) {
        const message = err && err.message ? err.message : String(err);
        showFormError(form, message);
        if (!form) {
            window.alert(message);
        }
    }

    function reload() {
        window.location.reload();
    }

    async function runForm(form, path, build) {
        clearFormError(form);
        try {
            await api(path, build(form));
            reload();
        } catch (err) {
            reportError(form, err);
        }
    }

    function buildSpace(form) {
        const body = { engine: field(form, "engine"), name: field(form, "name") };
        const page = Number(field(form, "page")) || 0;
        if (page > 0) {
            body.page = page;
        }
        optional(body, "comment", field(form, "comment"));
        return body;
    }

    function buildEnum(form) {
        const values = field(form, "values").split(",").map(function (v) {
            return v.trim();
        }).filter(Boolean);
        const body = { name: field(form, "name"), values: values };
        optional(body, "case_mode", field(form, "case_mode"));
        optional(body, "comment", field(form, "comment"));
        return body;
    }

    function buildSchema(form) {
        const body = { name: field(form, "name") };
        // 默认空间下拉值为 "engine:space"，拆成后端需要的两个字段。
        const space = field(form, "space");
        const sep = space.indexOf(":");
        if (sep > 0) {
            optional(body, "engine", space.slice(0, sep));
            optional(body, "space", space.slice(sep + 1));
        } else {
            optional(body, "space", space);
        }
        return body;
    }

    function buildTable(form) {
        const columns = [];
        form.querySelectorAll("#cols-body tr").forEach(function (tr) {
            const get = function (name) {
                const el = tr.querySelector('[name="' + name + '"]');
                return el ? String(el.value || "").trim() : "";
            };
            const has = function (name) {
                const el = tr.querySelector('[name="' + name + '"]');
                return !!(el && el.checked);
            };
            const name = get("col_name");
            const type = get("col_type");
            if (!name && !type) {
                return;
            }
            const column = {
                name: name,
                type: type,
                length: Number(get("col_length")) || 0,
                primary_key: has("col_pk"),
                nullable: has("col_notnull")
            };
            optional(column, "default", get("col_default"));
            columns.push(column);
        });
        const body = {
            name: field(form, "name"),
            schema: field(form, "schema"),
            engine: field(form, "engine"),
            columns: columns
        };
        optional(body, "space", field(form, "space"));
        optional(body, "comment", field(form, "comment"));
        return body;
    }

    function buildColumnAdd(form) {
        const body = {
            table: field(form, "table"),
            column: field(form, "column"),
            type: field(form, "type"),
            length: Number(field(form, "length")) || 0,
            nullable: checked(form, "nullable")
        };
        optional(body, "default", field(form, "default"));
        optional(body, "comment", field(form, "comment"));
        return body;
    }

    function buildColumnRename(form) {
        return {
            table: field(form, "table"),
            column: field(form, "column"),
            new_name: field(form, "new_name")
        };
    }

    function renderSequences(rows) {
        if (!rows.length) {
            return '<div class="empty"><i class="fa-solid fa-clock" aria-hidden="true"></i><strong>当前模式没有序列</strong></div>';
        }
        const head = "<thead><tr><th>名称</th><th>起始</th><th>步长</th><th>最小</th><th>最大</th><th>循环</th></tr></thead>";
        const body = rows.map(function (s) {
            return "<tr><td><span class=\"mono strong\">" + escapeHTML(s.Name) + "</span></td>" +
                "<td><span class=\"num\">" + escapeHTML(s.StartWith) + "</span></td>" +
                "<td><span class=\"num\">" + escapeHTML(s.IncrementBy) + "</span></td>" +
                "<td><span class=\"num\">" + escapeHTML(s.MinVal) + "</span></td>" +
                "<td><span class=\"num\">" + escapeHTML(s.MaxVal) + "</span></td>" +
                "<td>" + (s.IsCycle ? '<span class="tag local">是</span>' : '<span class="muted">否</span>') + "</td></tr>";
        }).join("");
        return '<div class="table-wrap"><table class="data-table">' + head + "<tbody>" + body + "</tbody></table></div>";
    }

    function filterSequences(all, schema) {
        if (!schema || schema === "main") {
            return all.filter(function (s) {
                return s.Name === "main" || s.Name.indexOf("main.") === 0 || s.Name.indexOf(".") < 0;
            });
        }
        const prefixName = schema + ".";
        return all.filter(function (s) {
            return s.Name === schema || s.Name.indexOf(prefixName) === 0;
        });
    }

    async function openDynamicDrawer(trigger, event) {
        event.preventDefault();
        event.stopPropagation();
        event.stopImmediatePropagation();
        const kind = trigger.getAttribute("data-ui-drawer");
        const selector = trigger.getAttribute("data-nss-drawer");
        const template = selector ? document.querySelector(selector) : null;
        if (!template) {
            return;
        }
        try {
            if (kind === "sequences") {
                const schema = trigger.getAttribute("data-schema") || "";
                const data = await api("/api/op/sequences", {});
                const all = Array.isArray(data.sequences) ? data.sequences : [];
                const host = templateRoot(template).querySelector(".sequence-drawer");
                if (host) {
                    const rows = filterSequences(all, schema);
                    host.innerHTML = '<p class="enum-drawer-meta">模式 ' + escapeHTML(schema) + " 共 " + rows.length + " 个序列。</p>" + renderSequences(rows);
                }
            } else if (kind === "ddl") {
                const table = trigger.getAttribute("data-table") || "";
                const data = await api("/api/op/table/ddl", { table: table });
                const code = templateRoot(template).querySelector("#ddl-code");
                if (code) {
                    code.textContent = String(data.sql || "");
                }
            }
            if (window.nss && window.nss.drawer) {
                window.nss.drawer.open({
                    side: trigger.getAttribute("data-nss-side") || "right",
                    size: trigger.getAttribute("data-nss-size") || "md",
                    title: trigger.getAttribute("data-nss-title") || "",
                    template: template
                });
            }
        } catch (err) {
            window.alert(err && err.message ? err.message : String(err));
        }
    }

    function openRenameDialog(trigger) {
        const template = document.querySelector("#column-rename-dialog");
        if (!template) {
            return;
        }
        const form = templateRoot(template).querySelector("form");
        if (form) {
            form.elements.table.value = trigger.getAttribute("data-table") || "";
            // 旧名称自动回填到「原列名」，新列名留空由用户输入。
            form.elements.column.value = trigger.getAttribute("data-column") || "";
            form.elements.new_name.value = "";
            clearFormError(form);
        }
        if (window.nss && window.nss.dialog) {
            window.nss.dialog.open({ title: "列改名", size: "md", template: template });
        }
    }

    async function dropColumn(trigger) {
        const table = trigger.getAttribute("data-table") || "";
        const column = trigger.getAttribute("data-column") || "";
        if (!window.confirm("确认删除列 " + table + "." + column + "？")) {
            return;
        }
        try {
            await api("/api/op/column/drop", { table: table, column: column });
            reload();
        } catch (err) {
            window.alert(err && err.message ? err.message : String(err));
        }
    }

    function addColumnRow(button) {
        const row = button.closest("tr");
        const body = row && row.parentNode;
        if (!row || !body) {
            return;
        }
        const clone = row.cloneNode(true);
        clone.querySelectorAll("input").forEach(function (el) {
            if (el.type === "checkbox") {
                el.checked = false;
            } else if (el.name === "col_type") {
                el.value = "VARCHAR";
            } else if (el.name === "col_length") {
                el.value = "64";
            } else {
                el.value = "";
            }
        });
        body.appendChild(clone);
    }

    function renderQuery(data) {
        const columns = Array.isArray(data.columns) ? data.columns : [];
        const rows = Array.isArray(data.rows) ? data.rows : [];
        const table = document.querySelector("#query-result");
        const wrap = document.querySelector("#query-result-wrap");
        const empty = document.querySelector("#query-empty");
        const count = document.querySelector("#query-count");
        const error = document.querySelector("#query-error");
        if (error) {
            error.hidden = true;
            error.textContent = "";
        }
        if (!table || !wrap) {
            return;
        }
        if (!columns.length) {
            table.querySelector("thead").innerHTML = "";
            table.querySelector("tbody").innerHTML = "";
            wrap.hidden = true;
            if (empty) {
                empty.hidden = false;
                empty.textContent = "语句已执行，影响 " + (Number(data.affected) || 0) + " 行。";
            }
            if (count) {
                count.textContent = String(Number(data.affected) || 0) + " 受影响";
            }
            return;
        }
        const head = "<tr>" + columns.map(function (c) {
            return '<th scope="col">' + escapeHTML(c) + "</th>";
        }).join("") + "</tr>";
        const body = rows.map(function (row) {
            return "<tr>" + row.map(function (cell) {
                return '<td class="mono small wrap">' + escapeHTML(cell) + "</td>";
            }).join("") + "</tr>";
        }).join("");
        table.querySelector("thead").innerHTML = head;
        table.querySelector("tbody").innerHTML = body;
        wrap.hidden = false;
        if (empty) {
            empty.hidden = rows.length > 0;
            empty.textContent = "查询没有返回数据行。";
        }
        if (count) {
            count.textContent = rows.length + " 行";
        }
    }

    async function runQuery(form) {
        const error = document.querySelector("#query-error");
        if (error) {
            error.hidden = true;
            error.textContent = "";
        }
        try {
            const data = await api("/api/query", {
                sql: field(form, "sql"),
                schema: field(form, "schema")
            });
            renderQuery(data);
        } catch (err) {
            if (error) {
                error.textContent = err && err.message ? err.message : String(err);
                error.hidden = false;
            }
        }
    }

    document.addEventListener("submit", function (event) {
        const form = event.target;
        if (!form || form.tagName !== "FORM") {
            return;
        }
        const routes = {
            "space-create-form": ["/api/op/space/create", buildSpace],
            "enum-create-form": ["/api/op/enum/create", buildEnum],
            "schema-create-form": ["/api/op/schema/create", buildSchema],
            "table-create-form": ["/api/op/table/create", buildTable],
            "column-add-form": ["/api/op/column/add", buildColumnAdd],
            "column-rename-form": ["/api/op/column/rename", buildColumnRename]
        };
        const route = routes[form.id];
        if (route) {
            event.preventDefault();
            event.stopImmediatePropagation();
            void runForm(form, route[0], route[1]);
            return;
        }
        if (form.id === "query-form") {
            event.preventDefault();
            event.stopImmediatePropagation();
            void runQuery(form);
        }
    }, true);

    document.addEventListener("click", function (event) {
        const trigger = event.target && event.target.closest
            ? event.target.closest("[data-ui-drawer], [data-ui-action], [data-col-add]")
            : null;
        if (!trigger) {
            return;
        }
        if (trigger.hasAttribute("data-ui-drawer")) {
            void openDynamicDrawer(trigger, event);
            return;
        }
        if (trigger.hasAttribute("data-col-add")) {
            event.preventDefault();
            addColumnRow(trigger);
            return;
        }
        const action = trigger.getAttribute("data-ui-action");
        if (action === "column-rename") {
            event.preventDefault();
            openRenameDialog(trigger);
        } else if (action === "column-drop") {
            event.preventDefault();
            void dropColumn(trigger);
        }
    }, true);
})();
