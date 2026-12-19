/*! nss-ui v0.1.0 | MIT | 2026-12-02 | 原生手写 · 零运行时依赖 · 由 build.py 拼接 */

// ---- src/js/core/dom.js ----

/*!
 * nss-ui dom
 * 最小 DOM 工具。不扩展原型，不引入选择器引擎。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const slice = Array.prototype.slice;

    function qs(selector, root) {
        return (root || document).querySelector(selector);
    }

    function qsa(selector, root) {
        return slice.call((root || document).querySelectorAll(selector));
    }

    function el(tag, options, children) {
        const node = document.createElement(tag);
        options = options || {};

        if (options.class) {
            node.className = options.class;
        }
        if (options.text != null) {
            node.textContent = String(options.text);
        }
        if (options.attrs) {
            Object.keys(options.attrs).forEach(function (name) {
                const value = options.attrs[name];
                if (value == null || value === false) {
                    return;
                }
                node.setAttribute(name, value === true ? '' : String(value));
            });
        }
        if (options.dataset) {
            Object.keys(options.dataset).forEach(function (key) {
                node.dataset[key] = String(options.dataset[key]);
            });
        }
        if (options.style) {
            Object.keys(options.style).forEach(function (key) {
                node.style[key] = options.style[key];
            });
        }
        if (options.on) {
            Object.keys(options.on).forEach(function (type) {
                node.addEventListener(type, options.on[type]);
            });
        }
        if (children != null) {
            (Array.isArray(children) ? children : [children]).forEach(function (child) {
                if (child == null || child === false) {
                    return;
                }
                node.appendChild(
                    typeof child === 'string' || typeof child === 'number'
                        ? document.createTextNode(String(child))
                        : child
                );
            });
        }
        return node;
    }

    function on(target, type, handler, options) {
        target.addEventListener(type, handler, options);
        return function off() {
            target.removeEventListener(type, handler, options);
        };
    }

    function splitNames(names) {
        return names
            .join(' ')
            .split(/\s+/)
            .filter(function (name) {
                return name.length > 0;
            });
    }

    function addClass(node, names) {
        splitNames(slice.call(arguments, 1)).forEach(function (name) {
            node.classList.add(name);
        });
        return node;
    }

    function removeClass(node, names) {
        splitNames(slice.call(arguments, 1)).forEach(function (name) {
            node.classList.remove(name);
        });
        return node;
    }

    function toggleClass(node, name, force) {
        node.classList.toggle(name, force);
        return node;
    }

    function hasClass(node, name) {
        return node.classList.contains(name);
    }

    function attr(node, name, value) {
        if (arguments.length < 3) {
            return node.getAttribute(name);
        }
        if (value == null || value === false) {
            node.removeAttribute(name);
        } else {
            node.setAttribute(name, value === true ? '' : String(value));
        }
        return node;
    }

    function closest(node, selector) {
        return node && node.closest ? node.closest(selector) : null;
    }

    function focusables(root) {
        return qsa(
            'a[href], button:not([disabled]), input:not([disabled]), ' +
                'select:not([disabled]), textarea:not([disabled]), ' +
                '[tabindex]:not([tabindex="-1"])',
            root
        ).filter(function (node) {
            return node.offsetParent !== null || node === document.activeElement;
        });
    }

    nss.dom = {
        qs: qs,
        qsa: qsa,
        el: el,
        on: on,
        addClass: addClass,
        removeClass: removeClass,
        toggleClass: toggleClass,
        hasClass: hasClass,
        attr: attr,
        closest: closest,
        focusables: focusables
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/core/event.js ----

/*!
 * nss-ui event
 * 事件委托、命名事件。所有卸载函数可直接调用。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});

    function on(root, type, selector, handler, options) {
        if (typeof selector === 'function') {
            options = handler;
            handler = selector;
            selector = null;
        }
        const listener = function (event) {
            if (!selector) {
                return handler.call(this, event);
            }
            const target = event.target && event.target.closest
                ? event.target.closest(selector)
                : null;
            if (target && root.contains(target)) {
                return handler.call(target, event, target);
            }
            return undefined;
        };
        root.addEventListener(type, listener, options);
        return function off() {
            root.removeEventListener(type, listener, options);
        };
    }

    function once(root, type, handler, options) {
        const off = on(root, type, function (event) {
            off();
            return handler.call(this, event);
        }, options);
        return off;
    }

    function emit(target, name, detail) {
        return target.dispatchEvent(
            new CustomEvent(name, {
                bubbles: true,
                cancelable: true,
                detail: detail
            })
        );
    }

    nss.event = {
        on: on,
        once: once,
        emit: emit
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/core/result.js ----

/*!
 * nss-ui result
 * 与 nss 后端一致的 Result 编解码；不做 schema 校验。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});

    const KNOWN_CODES = {
        OK: true,
        NOOP: true,
        PASS: true,
        GOTO: true,
        FAIL: true,
        ERROR: true,
        PARAM: true,
        AUTH: true,
        DENY: true,
        BUSY: true
    };

    const CODE_PATTERN = /^(?=.{2,16}$)[A-Z][A-Z0-9]*(?:([._-])[A-Z][A-Z0-9]*(?:\1[A-Z][A-Z0-9]*)?)?$/;

    const META_KEYS = {
        token: true,
        goto: true,
        stack: true,
        chunk: true,
        requestId: true,
        traceId: true,
        timestamp: true
    };

    function isKnownCode(code) {
        return Object.prototype.hasOwnProperty.call(KNOWN_CODES, code);
    }

    function isValidCode(code) {
        return typeof code === 'string' && CODE_PATTERN.test(code);
    }

    function decode(json) {
        if (!json || typeof json !== 'object' || Array.isArray(json)) {
            return { code: 'ERROR', text: '返回数据格式错误', data: null, meta: {} };
        }

        let code = json.code;
        const meta = json.meta && typeof json.meta === 'object' && !Array.isArray(json.meta)
            ? Object.assign({}, json.meta)
            : {};

        if (!isValidCode(code)) {
            meta._originalCode = code;
            code = 'ERROR';
        }

        return {
            code: code,
            text: typeof json.text === 'string' ? json.text : '',
            data: json.data === undefined ? null : json.data,
            meta: meta
        };
    }

    function encode(result) {
        result = result || {};
        const output = { code: result.code };
        if (result.text != null) {
            output.text = result.text;
        }
        if (result.data != null) {
            output.data = result.data;
        }
        if (result.meta && Object.keys(result.meta).length > 0) {
            output.meta = result.meta;
        }
        return output;
    }

    function isOk(result) {
        return !!result && (result.code === 'OK' || result.code === 'PASS' || result.code === 'NOOP');
    }

    nss.result = {
        KNOWN_CODES: KNOWN_CODES,
        META_KEYS: META_KEYS,
        isKnownCode: isKnownCode,
        isValidCode: isValidCode,
        decode: decode,
        encode: encode,
        isOk: isOk
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/core/api.js ----

/*!
 * nss-ui api
 * fetch + Result 解码。无第三方请求库。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const DEFAULT_TIMEOUT = 15000;
    let tokenValue = null;

    function readToken() {
        if (tokenValue) {
            return tokenValue;
        }
        const meta = document.querySelector('meta[name="nss-token"]');
        return meta ? meta.getAttribute('content') || '' : '';
    }

    function setToken(token) {
        tokenValue = token || null;
    }

    function newRequestId() {
        const stamp = Date.now().toString(36);
        const random = Math.random().toString(36).slice(2, 10);
        return 'nss-' + stamp + '-' + random;
    }

    function appendQuery(url, query) {
        if (!query) {
            return url;
        }
        const parts = [];
        Object.keys(query).forEach(function (key) {
            const value = query[key];
            if (value == null || value === '') {
                return;
            }
            if (Array.isArray(value)) {
                value.forEach(function (item) {
                    parts.push(encodeURIComponent(key) + '[]=' + encodeURIComponent(item));
                });
                return;
            }
            parts.push(encodeURIComponent(key) + '=' + encodeURIComponent(value));
        });
        if (parts.length === 0) {
            return url;
        }
        return url + (url.indexOf('?') === -1 ? '?' : '&') + parts.join('&');
    }

    function isPlainBody(body) {
        return (
            body != null &&
            typeof body === 'object' &&
            !(body instanceof FormData) &&
            !(body instanceof Blob) &&
            !(body instanceof URLSearchParams)
        );
    }

    function call(url, options) {
        options = options || {};

        if (typeof fetch !== 'function') {
            return Promise.reject({
                code: 'ERROR',
                text: '当前浏览器不支持 fetch'
            });
        }

        const controller = typeof AbortController === 'function' ? new AbortController() : null;
        const timeout = options.timeout || DEFAULT_TIMEOUT;
        const timer = controller
            ? setTimeout(function () {
                  controller.abort();
              }, timeout)
            : null;
        const externalSignal = options.signal;
        const onExternalAbort = function () {
            if (controller) {
                controller.abort();
            }
        };
        if (externalSignal && controller && !externalSignal.aborted) {
            externalSignal.addEventListener('abort', onExternalAbort, { once: true });
        }
        if (externalSignal && externalSignal.aborted) {
            return Promise.reject({ code: 'ABORTED', text: '请求已取消', url: url });
        }

        const headers = Object.assign({ Accept: 'application/json' }, options.headers || {});
        const token = options.token === undefined ? readToken() : options.token;
        if (token && !headers['X-Token'] && !headers['x-token']) {
            headers['X-Token'] = token;
        }
        if (!headers['X-Request-Id']) {
            headers['X-Request-Id'] = newRequestId();
        }

        let body = options.body;
        if (isPlainBody(body)) {
            if (!headers['Content-Type'] && !headers['content-type']) {
                headers['Content-Type'] = 'application/json';
            }
            body = JSON.stringify(body);
        }

        const method = (options.method || (body != null ? 'POST' : 'GET')).toUpperCase();
        const target = appendQuery(url, options.query);

        return fetch(target, {
            method: method,
            headers: headers,
            body: body,
            signal: controller ? controller.signal : externalSignal,
            credentials: options.credentials || 'same-origin',
            cache: options.cache || 'default'
        })
            .then(function (response) {
                if (!response.ok) {
                    const error = new Error('HTTP ' + response.status);
                    error.code = 'HTTP';
                    error.status = response.status;
                    error.url = target;
                    throw error;
                }
                return response.text().then(function (text) {
                    if (!text) {
                        return { code: 'NOOP', text: '', data: null, meta: {} };
                    }
                    try {
                        return nss.result.decode(JSON.parse(text));
                    } catch (error) {
                        error.code = 'ERROR';
                        error.text = '返回数据不是合法 JSON';
                        throw error;
                    }
                });
            })
            .then(function (result) {
                if (timer) {
                    clearTimeout(timer);
                }
                if (externalSignal) {
                    externalSignal.removeEventListener('abort', onExternalAbort);
                }
                return result;
            })
            .catch(function (error) {
                if (timer) {
                    clearTimeout(timer);
                }
                if (externalSignal) {
                    externalSignal.removeEventListener('abort', onExternalAbort);
                }
                if (error && error.name === 'AbortError') {
                    if (externalSignal && externalSignal.aborted) {
                        throw { code: 'ABORTED', text: '请求已取消', url: target };
                    }
                    throw { code: 'ERROR', text: '请求超时', url: target };
                }
                throw error;
            });
    }

    function get(url, options) {
        return call(url, Object.assign({}, options, { method: 'GET' }));
    }

    function post(url, body, options) {
        return call(url, Object.assign({}, options, { method: 'POST', body: body }));
    }

    nss.api = {
        call: call,
        get: get,
        post: post,
        setToken: setToken,
        newRequestId: newRequestId
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/core/validate.js ----

/*!
 * nss-ui validate
 * 纯数据校验：不碰 DOM，输出 { valid, errors }。
 * 表单视觉层（form.js）只负责把 errors 映射到字段。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});

    const MESSAGES = {
        required: '该项不能为空',
        email: '邮箱格式不正确',
        minLength: '长度不足',
        maxLength: '长度超出限制',
        pattern: '格式不正确',
        number: '必须是数字',
        integer: '必须是整数',
        url: '网址格式不正确',
        sameAs: '两次输入不一致'
    };

    function isEmpty(value) {
        if (value == null) {
            return true;
        }
        if (Array.isArray(value)) {
            return value.length === 0;
        }
        return String(value).trim() === '';
    }

    function lengthOf(value) {
        if (Array.isArray(value)) {
            return value.length;
        }
        return String(value == null ? '' : value).length;
    }

    const rules = {
        required: function (value) {
            return !isEmpty(value);
        },
        email: function (value) {
            return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(String(value));
        },
        minLength: function (value, rule) {
            return lengthOf(value) >= Number(rule.value);
        },
        maxLength: function (value, rule) {
            return lengthOf(value) <= Number(rule.value);
        },
        pattern: function (value, rule) {
            const pattern = rule.value instanceof RegExp ? rule.value : new RegExp(rule.value);
            return pattern.test(String(value));
        },
        number: function (value) {
            return value !== '' && Number.isFinite(Number(value));
        },
        integer: function (value) {
            return /^-?\d+$/.test(String(value));
        },
        url: function (value) {
            return /^https?:\/\/[^\s]+$/i.test(String(value));
        },
        sameAs: function (value, rule, values) {
            return value === values[rule.value];
        },
        custom: function (value, rule, values) {
            if (typeof rule.validate !== 'function') {
                return true;
            }
            return rule.validate(value, values);
        }
    };

    function normalize(rule) {
        if (typeof rule === 'string') {
            const parts = rule.split(':');
            return { rule: parts[0], value: parts.length > 1 ? parts.slice(1).join(':') : undefined };
        }
        return rule;
    }

    /**
     * @param {Object} values 表单值
     * @param {Object} schema { field: [rule, ...] }
     * @param {Object} messages 覆盖默认提示
     * @returns {{valid: boolean, errors: Object}}
     */
    function check(values, schema, messages) {
        const errors = {};
        const text = Object.assign({}, MESSAGES, messages || {});

        Object.keys(schema || {}).forEach(function (name) {
            const list = schema[name];
            const value = values ? values[name] : undefined;

            for (let index = 0; index < list.length; index += 1) {
                const rule = normalize(list[index]);
                if (isEmpty(value) && rule.rule !== 'required') {
                    continue;
                }
                const handler = rules[rule.rule];
                if (!handler) {
                    continue;
                }
                const result = handler(value, rule, values);
                if (result !== true) {
                    errors[name] = rule.message
                        || (typeof result === 'string' ? result : text[rule.rule])
                        || '校验未通过';
                    break;
                }
            }
        });

        return { valid: Object.keys(errors).length === 0, errors: errors };
    }

    nss.validators = nss.validators || {};

    nss.validate = {
        MESSAGES: MESSAGES,
        rules: rules,
        check: check
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/overlay.js ----

/*!
 * nss-ui overlay
 * 对话框与抽屉的共用内核：原生 <dialog>、内容加载、按钮、Promise、焦点/ESC/遮罩。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;
    const scriptCache = {};

    nss.handlers = nss.handlers || {};

    let seq = 0;

    function loadScript(url) {
        if (scriptCache[url]) {
            return scriptCache[url];
        }
        scriptCache[url] = new Promise(function (resolve, reject) {
            const script = document.createElement('script');
            script.src = url;
            script.async = true;
            script.onload = function () {
                resolve();
            };
            script.onerror = function () {
                delete scriptCache[url];
                reject(new Error('脚本加载失败：' + url));
            };
            document.head.appendChild(script);
        });
        return scriptCache[url];
    }

    function fetchText(url, signal) {
        return fetch(url, { credentials: 'same-origin', signal: signal }).then(function (response) {
            if (!response.ok) {
                throw new Error('内容加载失败：HTTP ' + response.status);
            }
            return response.text();
        });
    }

    function Overlay(options) {
        this.options = Object.assign(
            {
                kind: 'dialog',          // dialog | drawer
                side: 'right',           // drawer: right | left
                size: 'md',              // sm | md | lg
                title: '',
                content: '',
                html: null,
                node: null,
                template: null,
                url: null,
                iframe: false,
                script: null,
                handler: null,
                render: null,
                closable: true,
                buttons: undefined,
                className: '',
                loadingText: '加载中…',
                onOpen: null,
                onReady: null,
                onClose: null,
                resolve: null
            },
            options || {}
        );

        this.el = null;
        this.body = null;
        this.footer = null;
        this._finished = false;
        this._value = undefined;
        this._prevFocus = null;
        this._base = this.options.kind === 'drawer' ? 'nss-drawer' : 'nss-dialog';
        this._abort = typeof AbortController === 'function' ? new AbortController() : null;
        this.signal = this._abort ? this._abort.signal : undefined;
        this._build();
    }

    Overlay.prototype._classes = function () {
        const options = this.options;
        const classes = [this._base];
        if (this._base === 'nss-drawer') {
            if (options.side === 'left') {
                classes.push('nss-drawer--start');
            }
        }
        if (options.size === 'sm' || options.size === 'lg') {
            classes.push(this._base + '--' + options.size);
        }
        if (options.className) {
            classes.push(options.className);
        }
        return classes.join(' ');
    };

    Overlay.prototype._build = function () {
        const self = this;
        const options = this.options;
        const dialog = dom.el('dialog', {
            class: this._classes(),
            attrs: { 'aria-label': options.title || '对话框' }
        });
        this.el = dialog;

        if (options.title || options.closable) {
            const header = dom.el('div', {
                class:
                    this._base +
                    '__header' +
                    (options.title ? '' : ' nss-dialog__header--bare')
            });
            if (options.title) {
                header.appendChild(
                    dom.el('h2', {
                        class: this._base + '__title',
                        text: options.title
                    })
                );
            }
            if (options.closable) {
                const close = dom.el('button', {
                    class: 'nss-dialog__close',
                    text: '\u00d7',
                    attrs: { type: 'button', 'aria-label': '关闭' }
                });
                dom.on(close, 'click', function () {
                    self.close(false);
                });
                header.appendChild(close);
            }
            dialog.appendChild(header);
        }

        const body = dom.el('div', { class: this._base + '__body' });
        dialog.appendChild(body);
        this.body = body;

        if (options.buttons === undefined) {
            options.buttons = [{ text: '关闭', value: false }];
        }
        if (options.buttons && options.buttons.length > 0) {
            this._renderFooter(options.buttons);
        }

        dom.on(dialog, 'cancel', function (event) {
            if (!options.closable) {
                event.preventDefault();
                return;
            }
            self._value = false;
        });

        dom.on(dialog, 'close', function () {
            self._finish();
        });

        dom.on(dialog, 'click', function (event) {
            if (event.target === dialog && options.closable) {
                self.close(false);
            }
        });

        dom.on(dialog, 'click', function (event) {
            const closer = event.target.closest('[data-nss-close]');
            if (closer && dialog.contains(closer)) {
                self.close(false);
            }
        });

    };

    Overlay.prototype._renderFooter = function (buttons) {
        const self = this;
        if (this.footer && this.footer.parentNode) {
            this.footer.parentNode.removeChild(this.footer);
        }
        this.footer = null;
        if (!buttons || buttons.length === 0) {
            return;
        }

        const footer = dom.el('div', { class: this._base + '__footer' });
        buttons.forEach(function (item) {
            const button = dom.el('button', {
                class:
                    'nss-btn' +
                    (item.variant ? ' nss-btn--' + item.variant : ''),
                text: item.text,
                attrs: {
                    type: 'button',
                    disabled: item.disabled ? true : null
                }
            });
            dom.on(button, 'click', function () {
                self._value = item.value;
                if (typeof item.onClick === 'function') {
                    const result = item.onClick(self);
                    if (result === false) {
                        return;
                    }
                }
                self.close(item.value);
            });
            footer.appendChild(button);
        });
        this.el.appendChild(footer);
        this.footer = footer;
    };

    Overlay.prototype.setButtons = function (buttons) {
        this.options.buttons = buttons;
        this._renderFooter(buttons);
        return this;
    };

    Overlay.prototype.setTitle = function (title) {
        const node = this.el.querySelector(
            '.nss-dialog__title, .nss-drawer__title'
        );
        if (node) {
            node.textContent = title;
        }
        return this;
    };

    Overlay.prototype.setLoading = function (text) {
        this.body.className = this._base + '__body';
        this.body.innerHTML = '';
        this.body.appendChild(
            dom.el('div', {
                class: 'nss-overlay__loading',
                text: text || this.options.loadingText
            })
        );
        return this;
    };

    Overlay.prototype.setError = function (error) {
        const message =
            typeof error === 'string'
                ? error
                : (error && error.message) || '加载失败';
        this.body.className = this._base + '__body';
        this.body.innerHTML = '';
        this.body.appendChild(
            dom.el('div', { class: 'nss-overlay__error', text: message })
        );
        return this;
    };

    Overlay.prototype._context = function () {
        const self = this;
        return {
            overlay: self,
            el: self.el,
            body: self.body,
            form: self.body.querySelector('form'),
            api: nss.api,
            signal: self.signal,
            close: function (value) {
                self.close(value);
            },
            setButtons: function (buttons) {
                self.setButtons(buttons);
            },
            setTitle: function (title) {
                self.setTitle(title);
            },
            setLoading: function (text) {
                self.setLoading(text);
            },
            setError: function (error) {
                self.setError(error);
            }
        };
    };

    Overlay.prototype._load = function () {
        const self = this;
        const options = this.options;

        function finish() {
            if (self._finished) {
                return;
            }
            const ctx = self._context();
            const scripts = options.script
                ? (Array.isArray(options.script) ? options.script : [options.script])
                : [];
            let chain = Promise.resolve();

            scripts.forEach(function (url) {
                chain = chain.then(function () {
                    return loadScript(url);
                });
            });

            return chain
                .then(function () {
                    if (self._finished) {
                        return;
                    }
                    if (options.handler) {
                        const handler =
                            typeof options.handler === 'function'
                                ? options.handler
                                : nss.handlers[options.handler];
                        if (!handler) {
                            throw new Error('未找到处理器：' + options.handler);
                        }
                        handler(ctx);
                    }
                    if (typeof options.onReady === 'function') {
                        options.onReady(ctx);
                    }
                    self._focusBody();
                });
        }

        if (options.iframe && options.url) {
            this.body.className =
                this._base + '__body ' + this._base + '__body--flush nss-overlay__body--frame';
            this.body.innerHTML = '';
            const loading = dom.el('div', {
                class: 'nss-overlay__loading nss-overlay__loading--overlay',
                text: options.loadingText || '加载中…'
            });
            const frame = dom.el('iframe', {
                class: 'nss-overlay__frame',
                attrs: {
                    title: options.title || '内容'
                }
            });
            frame.style.visibility = 'hidden';

            // 先挂 onload，再设置 src：同一个 URL 第二次打开时可能命中缓存，
            // iframe 会在 HEAD 探测之前就 loaded，先挂监听才不会一直等。
            const frameReady = new Promise(function (resolve, reject) {
                frame.onload = function () {
                    resolve();
                };
                frame.onerror = function () {
                    reject(new Error('页面加载失败'));
                };
            });
            frame.src = options.url;
            this.body.appendChild(frame);
            this.body.appendChild(loading);

            // iframe 的 onload 无法区分 HTTP 错误，先用 HEAD 探一次状态
            return fetch(options.url, {
                method: 'HEAD',
                credentials: 'same-origin',
                signal: this.signal
            })
                .then(function (response) {
                    if (!response.ok && response.status !== 405) {
                        throw new Error('内容加载失败：HTTP ' + response.status);
                    }
                    return frameReady;
                })
                .then(function () {
                    if (self._finished) {
                        return;
                    }
                    loading.parentNode.removeChild(loading);
                    frame.style.visibility = 'visible';
                    return finish();
                })
                .catch(function (error) {
                    if (!self._finished && error.name !== 'AbortError') {
                        self.setError(error);
                    }
                });
        }

        if (options.url) {
            this.setLoading();
            return fetchText(options.url, this.signal)
                .then(function (html) {
                    if (self._finished) {
                        return;
                    }
                    self.body.className = self._base + '__body';
                    self.body.innerHTML = html;
                })
                .then(finish)
                .catch(function (error) {
                    if (!self._finished && error.name !== 'AbortError') {
                        self.setError(error);
                    }
                });
        }

        if (options.template) {
            const source =
                typeof options.template === 'string'
                    ? dom.qs(options.template)
                    : options.template;
            if (!source) {
                this.setError('模板不存在：' + options.template);
                return Promise.resolve();
            }
            this.body.appendChild(
                source.tagName === 'TEMPLATE'
                    ? source.content.cloneNode(true)
                    : source.cloneNode(true)
            );
        } else if (options.node) {
            this.body.appendChild(options.node);
        } else if (options.html != null) {
            this.body.innerHTML = String(options.html);
        } else if (typeof options.render === 'function') {
            const result = options.render(this._context());
            if (result && typeof result.then === 'function') {
                return result.then(finish);
            }
            if (result && result.nodeType) {
                this.body.appendChild(result);
            }
        } else if (options.content) {
            this.body.classList.add(this._base + '__body--text');
            this.body.textContent = String(options.content);
        }

        return finish();
    };

    Overlay.prototype._focusBody = function () {
        const target =
            this.body.querySelector('[autofocus]') ||
            this.body.querySelector(
                'input:not([type="hidden"]):not([disabled]), select:not([disabled]), textarea:not([disabled])'
            ) ||
            this.body.querySelector('button:not([disabled]), a[href]');
        if (target && typeof target.focus === 'function') {
            target.focus();
        }
    };

    Overlay.prototype.open = function () {
        if (this.el.open) {
            return this;
        }
        this._prevFocus = document.activeElement;
        document.body.appendChild(this.el);
        this.el.showModal();
        if (typeof this.options.onOpen === 'function') {
            this.options.onOpen(this._context());
        }
        this._load().catch(function (error) {
            if (!this._finished) {
                this.setError(error);
            }
        }.bind(this));
        return this;
    };

    Overlay.prototype.close = function (value) {
        if (this._finished) {
            return;
        }
        this._value = value;
        if (this._abort) {
            this._abort.abort();
        }
        if (this.el && this.el.open) {
            this.el.close();
        }
        this._finish();
    };

    Overlay.prototype._finish = function () {
        if (this._finished) {
            return;
        }
        this._finished = true;
        const value = this._value;
        if (this.el && this.el.parentNode) {
            this.el.parentNode.removeChild(this.el);
        }
        if (this._prevFocus && typeof this._prevFocus.focus === 'function') {
            this._prevFocus.focus();
        }
        if (typeof this.options.onClose === 'function') {
            this.options.onClose(value);
        }
        if (typeof this.options.resolve === 'function') {
            this.options.resolve(value);
        }
    };

    Overlay.prototype.destroy = function () {
        this.close(false);
    };

    nss.overlay = {
        create: function (options) {
            return new Overlay(options);
        }
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/dialog.js ----

/*!
 * nss-ui dialog
 * 对话框：内容来源、长文本、输入、单选；底层复用 overlay.js。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    let seq = 0;

    function create(options) {
        return nss.overlay.create(Object.assign({ kind: 'dialog' }, options));
    }

    function open(options) {
        return create(options).open();
    }

    function alert(options) {
        const config = typeof options === 'string' ? { content: options } : Object.assign({}, options);
        return new Promise(function (resolve) {
            config.resolve = resolve;
            config.title = config.title || '提示';
            config.buttons = config.buttons || [
                { text: '知道了', value: true, variant: 'primary' }
            ];
            create(config).open();
        });
    }

    function confirm(options) {
        const config = typeof options === 'string' ? { content: options } : Object.assign({}, options);
        return new Promise(function (resolve) {
            config.resolve = function (value) {
                resolve(value === true);
            };
            config.title = config.title || '请确认';
            config.buttons = config.buttons || [
                { text: config.cancelText || '取消', value: false },
                { text: config.confirmText || '确定', value: true, variant: 'primary' }
            ];
            create(config).open();
        });
    }

    function prompt(options) {
        const config = typeof options === 'string' ? { content: options } : Object.assign({}, options);
        const id = 'nss-prompt-' + (++seq);
        const wrapper = dom.el('div');
        if (config.content) {
            wrapper.appendChild(
                dom.el('div', { class: 'nss-dialog__text', text: config.content })
            );
        }

        const field = dom.el('div', { class: 'nss-field' });
        field.appendChild(
            dom.el('label', {
                class: 'nss-label',
                text: config.label || '内容',
                attrs: { for: id }
            })
        );
        const input = config.multiline
            ? dom.el('textarea', {
                  class: 'nss-textarea',
                  attrs: { id: id, name: 'value', placeholder: config.placeholder || '' }
              })
            : dom.el('input', {
                  class: 'nss-input',
                  attrs: {
                      id: id,
                      name: 'value',
                      type: 'text',
                      placeholder: config.placeholder || ''
                  }
              });
        input.value = config.value == null ? '' : String(config.value);
        field.appendChild(input);
        wrapper.appendChild(field);

        return new Promise(function (resolve) {
            create({
                title: config.title || '请输入',
                size: config.size || 'md',
                node: wrapper,
                resolve: resolve,
                buttons: [
                    { text: config.cancelText || '取消', value: null },
                    {
                        text: config.confirmText || '确定',
                        variant: 'primary',
                        onClick: function (overlay) {
                            const value = input.value;
                            if (config.required !== false && value.trim() === '') {
                                nss.form.setError(input, config.message || '请输入内容');
                                input.focus();
                                return false;
                            }
                            nss.form.clearError(input);
                            overlay.close(value);
                            return false;
                        }
                    }
                ],
                onReady: function () {
                    input.focus();
                }
            }).open();
        });
    }

    function choice(options) {
        const config = Object.assign(
            {
                title: '请选择',
                content: '',
                options: [],
                required: true,
                cancelText: '取消',
                confirmText: '确定'
            },
            options || {}
        );
        const name = 'nss-choice-' + (++seq);
        const wrapper = dom.el('div');

        if (config.content) {
            wrapper.appendChild(
                dom.el('div', { class: 'nss-dialog__text', text: config.content })
            );
        }

        const list = dom.el('div', { class: 'nss-choice' });
        config.options.forEach(function (item) {
            const label = dom.el('label', { class: 'nss-choice__item' });
            label.appendChild(
                dom.el('input', {
                    attrs: {
                        type: 'radio',
                        name: name,
                        value: String(item.value)
                    }
                })
            );
            const body = dom.el('span', { class: 'nss-choice__body' });
            body.appendChild(
                dom.el('span', { class: 'nss-choice__label', text: item.label })
            );
            if (item.desc) {
                body.appendChild(
                    dom.el('span', { class: 'nss-choice__desc', text: item.desc })
                );
            }
            label.appendChild(body);
            list.appendChild(label);
        });
        wrapper.appendChild(list);

        const error = dom.el('div', {
            class: 'nss-form-error',
            attrs: { hidden: true }
        });
        wrapper.appendChild(error);

        return new Promise(function (resolve) {
            create({
                title: config.title,
                size: config.size || 'md',
                node: wrapper,
                resolve: resolve,
                buttons: [
                    { text: config.cancelText, value: null },
                    {
                        text: config.confirmText,
                        variant: 'primary',
                        onClick: function (overlay) {
                            const checked = wrapper.querySelector(
                                'input[type="radio"]:checked'
                            );
                            if (!checked && config.required) {
                                error.hidden = false;
                                error.textContent = config.message || '请选择一项';
                                return false;
                            }
                            overlay.close(checked ? checked.value : null);
                            return false;
                        }
                    }
                ]
            }).open();
        });
    }

    function bind(root) {
        dom.qsa('[data-nss-dialog]', root).forEach(function (trigger) {
            if (trigger.__nssDialogBound) {
                return;
            }
            trigger.__nssDialogBound = true;
            dom.on(trigger, 'click', function (event) {
                event.preventDefault();
                const selector = trigger.getAttribute('data-nss-dialog');
                const source = selector ? dom.qs(selector) : null;
                if (!source) {
                    return;
                }
                open({
                    title: trigger.getAttribute('data-nss-title') || '',
                    size: trigger.getAttribute('data-nss-size') || 'md',
                    template: source
                });
            });
        });
    }

    nss.dialog = {
        create: create,
        open: open,
        alert: alert,
        confirm: confirm,
        prompt: prompt,
        choice: choice,
        bind: bind
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/drawer.js ----

/*!
 * nss-ui drawer
 * 抽屉：左右两侧、内容来源与对话框一致；底层复用 overlay.js。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    function create(options) {
        return nss.overlay.create(
            Object.assign({ kind: 'drawer', side: 'right' }, options)
        );
    }

    function open(options) {
        return create(options).open();
    }

    function bind(root) {
        dom.qsa('[data-nss-drawer]', root).forEach(function (trigger) {
            if (trigger.__nssDrawerBound) {
                return;
            }
            trigger.__nssDrawerBound = true;
            dom.on(trigger, 'click', function (event) {
                event.preventDefault();
                const selector = trigger.getAttribute('data-nss-drawer');
                const source = selector ? dom.qs(selector) : null;
                const config = {
                    side: trigger.getAttribute('data-nss-side') || 'right',
                    size: trigger.getAttribute('data-nss-size') || 'md',
                    title: trigger.getAttribute('data-nss-title') || '',
                    template: source || null,
                    url: trigger.getAttribute('data-nss-url') || null,
                    script: trigger.getAttribute('data-nss-script') || null,
                    handler: trigger.getAttribute('data-nss-handler') || null,
                    iframe: trigger.getAttribute('data-nss-iframe') === 'true'
                };
                if (!config.template && !config.url && !trigger.getAttribute('data-nss-empty')) {
                    return;
                }
                open(config);
            });
        });
    }

    nss.drawer = {
        create: create,
        open: open,
        bind: bind
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/toast.js ----

/*!
 * nss-ui toast
 * 轻提示：只做 DOM，不占用页面布局。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;
    const MAX_VISIBLE = 5;

    let container = null;

    function getContainer() {
        if (!container || !container.isConnected) {
            container = dom.el('div', {
                class: 'nss-toasts',
                attrs: { role: 'status', 'aria-live': 'polite' }
            });
            document.body.appendChild(container);
        }
        return container;
    }

    function show(message, options) {
        options = typeof options === 'string' ? { type: options } : options || {};
        const type = options.type || 'info';
        const duration = options.duration == null ? 3000 : options.duration;
        const root = getContainer();

        const toast = dom.el('div', {
            class: 'nss-toast nss-toast--' + type
        });
        toast.appendChild(
            dom.el('div', { class: 'nss-toast__message', text: message })
        );

        let timer = null;
        let closed = false;

        function close() {
            if (closed) {
                return;
            }
            closed = true;
            if (timer) {
                clearTimeout(timer);
            }
            if (toast.parentNode) {
                toast.parentNode.removeChild(toast);
            }
            if (typeof options.onClose === 'function') {
                options.onClose();
            }
        }

        const closeButton = dom.el('button', {
            class: 'nss-toast__close',
            text: '\u00d7',
            attrs: { type: 'button', 'aria-label': '关闭提示' }
        });
        dom.on(closeButton, 'click', close);
        toast.appendChild(closeButton);

        function startTimer() {
            if (duration > 0) {
                timer = setTimeout(close, duration);
            }
        }

        dom.on(toast, 'mouseenter', function () {
            if (timer) {
                clearTimeout(timer);
                timer = null;
            }
        });
        dom.on(toast, 'mouseleave', startTimer);

        root.appendChild(toast);
        while (root.children.length > MAX_VISIBLE) {
            root.removeChild(root.firstChild);
        }
        startTimer();

        return { el: toast, close: close };
    }

    function shortcut(type) {
        return function (message, options) {
            return show(message, Object.assign({}, options, { type: type }));
        };
    }

    nss.toast = {
        show: show,
        info: shortcut('info'),
        success: shortcut('success'),
        warning: shortcut('warning'),
        error: shortcut('danger'),
        danger: shortcut('danger'),
        clear: function () {
            if (container) {
                container.innerHTML = '';
            }
        }
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/dropdown.js ----

/*!
 * nss-ui dropdown
 * 声明式下拉菜单；键盘可开合、可导航。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    const ITEM_SELECTOR = '.nss-dropdown__item';

    function Dropdown(root) {
        this.root = root;
        this.toggle = dom.qs('[data-nss-dropdown-toggle]', root) || dom.qs('button', root);
        this.menu =
            dom.qs('[data-nss-dropdown-menu]', root) || dom.qs('.nss-dropdown__menu', root);
        this.isOpen = false;
        if (!this.toggle || !this.menu) {
            return;
        }
        this.menu.hidden = true;
        if (!this.menu.hasAttribute('role')) {
            this.menu.setAttribute('role', 'menu');
        }
        dom.qsa(ITEM_SELECTOR, this.menu).forEach(function (item) {
            if (!item.hasAttribute('role')) {
                item.setAttribute('role', 'menuitem');
            }
        });
        this.toggle.setAttribute('aria-haspopup', 'true');
        this.toggle.setAttribute('aria-expanded', 'false');
        this._bind();
    }

    Dropdown.prototype._items = function () {
        return dom.qsa(ITEM_SELECTOR, this.menu).filter(function (item) {
            return !item.disabled;
        });
    };

    Dropdown.prototype._bind = function () {
        const self = this;

        dom.on(this.toggle, 'click', function (event) {
            event.preventDefault();
            self.toggleOpen();
        });

        dom.on(this.toggle, 'keydown', function (event) {
            if (event.key === 'ArrowDown' || event.key === 'Enter' || event.key === ' ') {
                event.preventDefault();
                self.open(true);
            }
        });

        dom.on(this.menu, 'click', function (event) {
            const item = event.target.closest(ITEM_SELECTOR);
            if (item && !item.hasAttribute('data-nss-keep-open')) {
                self.close(false);
            }
        });

        dom.on(this.menu, 'keydown', function (event) {
            const items = self._items();
            const index = items.indexOf(document.activeElement);
            if (event.key === 'ArrowDown') {
                event.preventDefault();
                items[(index + 1) % items.length].focus();
            } else if (event.key === 'ArrowUp') {
                event.preventDefault();
                items[(index - 1 + items.length) % items.length].focus();
            } else if (event.key === 'Home') {
                event.preventDefault();
                items[0].focus();
            } else if (event.key === 'End') {
                event.preventDefault();
                items[items.length - 1].focus();
            } else if (event.key === 'Escape') {
                event.preventDefault();
                self.close(true);
            }
        });

        dom.on(document, 'click', function (event) {
            if (self.isOpen && !self.root.contains(event.target)) {
                self.close(false);
            }
        });

        dom.on(document, 'keydown', function (event) {
            if (self.isOpen && event.key === 'Escape') {
                self.close(true);
            }
        });
    };

    Dropdown.prototype.open = function (focusFirst) {
        if (this.isOpen) {
            return this;
        }
        const self = this;
        dom.qsa('[data-nss-dropdown].is-open').forEach(function (other) {
            if (other !== self.root && other.__nssDropdown) {
                other.__nssDropdown.close(false);
            }
        });
        this.isOpen = true;
        this.menu.hidden = false;
        this.root.classList.add('is-open');
        this.toggle.setAttribute('aria-expanded', 'true');
        if (focusFirst) {
            const items = this._items();
            if (items.length > 0) {
                items[0].focus();
            }
        }
        nss.event.emit(this.root, 'nss:dropdown-open');
        return this;
    };

    Dropdown.prototype.close = function (restoreFocus) {
        if (!this.isOpen) {
            return this;
        }
        this.isOpen = false;
        this.menu.hidden = true;
        this.root.classList.remove('is-open');
        this.toggle.setAttribute('aria-expanded', 'false');
        if (restoreFocus) {
            this.toggle.focus();
        }
        nss.event.emit(this.root, 'nss:dropdown-close');
        return this;
    };

    Dropdown.prototype.toggleOpen = function () {
        return this.isOpen ? this.close(false) : this.open(false);
    };

    function init(root) {
        dom.qsa('[data-nss-dropdown]', root).forEach(function (element) {
            if (element.__nssDropdown) {
                return;
            }
            const instance = new Dropdown(element);
            if (instance.toggle && instance.menu) {
                element.__nssDropdown = instance;
            }
        });
    }

    nss.dropdown = {
        init: init,
        create: function (element) {
            return new Dropdown(element);
        }
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/tabs.js ----

/*!
 * nss-ui tabs
 * WAI-ARIA tabs 的轻量实现：方向键、Home/End、点击。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    function Tabs(root) {
        this.root = root;
        this.tabs = dom.qsa('[role="tab"]', root);
        this.panels = this.tabs.map(function (tab) {
            const id = tab.getAttribute('aria-controls');
            return id ? document.getElementById(id) : null;
        });
        this.activeIndex = -1;
        if (this.tabs.length === 0) {
            return;
        }
        this._bind();
        let initial = 0;
        this.tabs.forEach(function (tab, index) {
            if (tab.getAttribute('aria-selected') === 'true') {
                initial = index;
            }
        });
        this.select(initial, false);
    }

    Tabs.prototype._bind = function () {
        const self = this;

        this.tabs.forEach(function (tab, index) {
            dom.on(tab, 'click', function (event) {
                event.preventDefault();
                self.select(index, false);
            });
            dom.on(tab, 'keydown', function (event) {
                let next = index;
                if (event.key === 'ArrowRight') {
                    next = (index + 1) % self.tabs.length;
                } else if (event.key === 'ArrowLeft') {
                    next = (index - 1 + self.tabs.length) % self.tabs.length;
                } else if (event.key === 'Home') {
                    next = 0;
                } else if (event.key === 'End') {
                    next = self.tabs.length - 1;
                } else {
                    return;
                }
                event.preventDefault();
                self.select(next, true);
            });
        });
    };

    Tabs.prototype.select = function (index, focus) {
        if (index < 0 || index >= this.tabs.length) {
            return;
        }
        this.tabs.forEach(function (tab, i) {
            const selected = i === index;
            tab.setAttribute('aria-selected', selected ? 'true' : 'false');
            tab.setAttribute('tabindex', selected ? '0' : '-1');
        });
        this.panels.forEach(function (panel, i) {
            if (!panel) {
                return;
            }
            if (i === index) {
                panel.removeAttribute('hidden');
            } else {
                panel.setAttribute('hidden', '');
            }
        });
        this.activeIndex = index;
        if (focus) {
            this.tabs[index].focus();
        }
        nss.event.emit(this.root, 'nss:tab-change', {
            index: index,
            tab: this.tabs[index],
            panel: this.panels[index]
        });
    };

    function init(root) {
        dom.qsa('[data-nss-tabs]', root).forEach(function (element) {
            if (element.__nssTabs) {
                return;
            }
            const instance = new Tabs(element);
            if (instance.tabs.length > 0) {
                element.__nssTabs = instance;
            }
        });
    }

    nss.tabs = {
        init: init,
        create: function (element) {
            return new Tabs(element);
        }
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/form.js ----

/*!
 * nss-ui form
 * 原生表单工具：序列化、错误展示、整体校验。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    function serialize(form) {
        const data = new FormData(form);
        const output = {};
        data.forEach(function (value, key) {
            if (Object.prototype.hasOwnProperty.call(output, key)) {
                if (!Array.isArray(output[key])) {
                    output[key] = [output[key]];
                }
                output[key].push(value);
            } else {
                output[key] = value;
            }
        });
        return output;
    }

    function fieldOf(input) {
        return input.closest('.nss-field') || input.parentElement;
    }

    function setError(input, message) {
        const field = fieldOf(input);
        if (!field) {
            return;
        }
        field.classList.add('is-invalid');
        input.setAttribute('aria-invalid', 'true');
        let messageNode = field.querySelector('.nss-error');
        if (!messageNode) {
            messageNode = dom.el('div', { class: 'nss-error' });
            messageNode.id = 'nss-error-' + Math.random().toString(36).slice(2, 9);
            field.appendChild(messageNode);
        }
        messageNode.textContent = message || '该项填写有误';
        input.setAttribute('aria-describedby', messageNode.id);
    }

    function clearError(input) {
        const field = fieldOf(input);
        if (!field) {
            return;
        }
        field.classList.remove('is-invalid');
        input.removeAttribute('aria-invalid');
        input.removeAttribute('aria-describedby');
        const messageNode = field.querySelector('.nss-error');
        if (messageNode) {
            messageNode.textContent = '';
        }
    }

    function validate(form) {
        let firstInvalid = null;
        dom.qsa('input, select, textarea', form).forEach(function (input) {
            if (input.disabled || input.type === 'hidden') {
                return;
            }
            if (!input.checkValidity()) {
                setError(input, input.validationMessage);
                if (!firstInvalid) {
                    firstInvalid = input;
                }
            } else {
                clearError(input);
            }
        });
        if (firstInvalid) {
            firstInvalid.focus();
        }
        return !firstInvalid;
    }

    function inputByName(form, name) {
        return dom.qsa('[name]', form).filter(function (input) {
            return input.name === name;
        })[0] || null;
    }

    function clearAll(form) {
        dom.qsa('input, select, textarea', form).forEach(clearError);
        setFormError(form, '');
    }

    function setFormError(form, message) {
        let node = form.querySelector('.nss-form-error');
        if (!message) {
            if (node) {
                node.textContent = '';
                node.hidden = true;
            }
            return;
        }
        if (!node) {
            node = dom.el('div', {
                class: 'nss-form-error',
                attrs: { role: 'alert' }
            });
            form.insertBefore(node, form.firstChild);
        }
        node.textContent = message;
        node.hidden = false;
    }

    function applyErrors(form, errors) {
        let first = null;
        Object.keys(errors || {}).forEach(function (name) {
            const input = inputByName(form, name);
            if (input) {
                setError(input, errors[name]);
                if (!first) {
                    first = input;
                }
            }
        });
        if (first) {
            first.focus();
        }
        return first;
    }

    function setSubmitting(form, busy) {
        form.setAttribute('aria-busy', busy ? 'true' : 'false');
        dom.qsa('button[type="submit"], button:not([type])', form).forEach(function (button) {
            if (busy) {
                button.dataset.nssPrevDisabled = button.disabled ? '1' : '0';
                button.disabled = true;
                button.classList.add('is-loading');
            } else {
                button.disabled = button.dataset.nssPrevDisabled === '1';
                button.classList.remove('is-loading');
                delete button.dataset.nssPrevDisabled;
            }
        });
    }

    /**
     * 把一份纯数据 schema 绑定到表单上。
     * 数据校验在 core/validate.js；这里只负责取值、错误映射、提交状态。
     */
    function bind(form, options) {
        if (form.__nssFormController) {
            return form.__nssFormController;
        }

        options = options || {};
        const schema = options.schema || {};

        const controller = {
            form: form,
            schema: schema,

            values: function () {
                return serialize(form);
            },

            validateValues: function (values) {
                return nss.validate.check(values || serialize(form), schema, options.messages);
            },

            validate: function () {
                const result = controller.validateValues(serialize(form));
                clearAll(form);
                if (!result.valid) {
                    applyErrors(form, result.errors);
                }
                return result.valid;
            },

            applyErrors: function (errors) {
                return applyErrors(form, errors);
            },

            clearErrors: function () {
                clearAll(form);
            },

            setError: function (name, message) {
                const input = inputByName(form, name);
                if (input) {
                    setError(input, message);
                } else {
                    setFormError(form, message);
                }
            },

            setFormError: function (message) {
                setFormError(form, message);
            },

            setSubmitting: function (busy) {
                setSubmitting(form, !!busy);
            },

            submit: function (handler) {
                const values = serialize(form);
                const result = controller.validateValues(values);
                clearAll(form);
                if (!result.valid) {
                    applyErrors(form, result.errors);
                    return Promise.resolve(false);
                }

                const helpers = {
                    controller: controller,
                    values: values,
                    setServerErrors: function (errors) {
                        applyErrors(form, errors || {});
                    },
                    setError: function (message) {
                        setFormError(form, message);
                    }
                };

                controller.setSubmitting(true);
                return Promise.resolve(handler(values, helpers))
                    .then(function (value) {
                        controller.setSubmitting(false);
                        return value;
                    })
                    .catch(function (error) {
                        controller.setSubmitting(false);
                        setFormError(form, error && error.message ? error.message : '提交失败');
                        throw error;
                    });
            },

            onSubmit: function (handler) {
                form.addEventListener('submit', function (event) {
                    event.preventDefault();
                    controller.submit(handler);
                });
                return controller;
            }
        };

        form.__nssFormController = controller;
        return controller;
    }

    /**
     * 把“表单片段 + 业务校验器 + 外部提交行为”接起来。
     * 业务校验器只返回是否允许继续；按钮和提交后的行为由调用方决定。
     */
    function submitOverlay(overlay, options) {
        options = options || {};
        if (!overlay || !overlay.body) {
            return Promise.resolve(false);
        }
        const form = overlay.body.querySelector('form');
        if (!form) {
            return Promise.resolve(false);
        }

        const controller = bind(form, { schema: options.schema || {} });
        const values = controller.values();

        // 1) 视觉/格式校验
        if (!controller.validate()) {
            return Promise.resolve(false);
        }

        // 2) 业务校验：只回答“能不能继续下一步”
        const validator =
            typeof options.validator === 'function'
                ? options.validator
                : nss.validators && nss.validators[options.validator];

        const business = validator
            ? Promise.resolve(
                  validator(values, {
                      form: form,
                      values: values,
                      controller: controller,
                      overlay: overlay,
                      setErrors: function (errors) {
                          controller.applyErrors(errors);
                      }
                  })
              )
            : Promise.resolve(true);

        return business.then(function (allowed) {
            if (allowed === false) {
                return false;
            }
            if (typeof options.submit !== 'function') {
                return true;
            }

            // 3) 提交行为由外部注入
            return controller
                .submit(function (submitValues, helpers) {
                    return Promise.resolve(
                        options.submit(submitValues, {
                            controller: controller,
                            overlay: overlay,
                            signal: overlay.signal,
                            setServerErrors: helpers.setServerErrors,
                            setError: helpers.setError
                        })
                    ).then(function (result) {
                        if (
                            result &&
                            result.code &&
                            nss.result &&
                            !nss.result.isOk(result)
                        ) {
                            if (result.data && result.data.fieldErrors) {
                                helpers.setServerErrors(result.data.fieldErrors);
                            }
                            helpers.setError(result.text || '提交失败');
                            return false;
                        }
                        return result;
                    });
                })
                .catch(function (error) {
                    controller.setFormError(
                        error && error.message ? error.message : '提交失败'
                    );
                    return false;
                });
        });
    }

    nss.form = {
        serialize: serialize,
        setError: setError,
        clearError: clearError,
        validate: validate,
        bind: bind,
        submitOverlay: submitOverlay,
        applyErrors: function (form, errors) {
            return applyErrors(form, errors);
        },
        setFormError: setFormError
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/editor.js ----

/*!
 * nss-ui editor
 * 轻量富文本编辑器：可扩展工具栏、严格 HTML 输出、图片/音频/CSV/图标/动作。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;

    function el(tag, className, text) {
        const node = document.createElement(tag);
        if (className) {
            node.className = className;
        }
        if (text != null) {
            node.textContent = text;
        }
        return node;
    }

    function closest(node, selector, root) {
        let current = node;
        while (current && current !== root) {
            if (current.nodeType === 1 && current.matches(selector)) {
                return current;
            }
            current = current.parentNode;
        }
        return null;
    }

    function escapeHtml(value) {
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function escapeAttr(value) {
        return escapeHtml(value).replace(/`/g, '&#96;');
    }

    function normalizeUrl(value) {
        return String(value == null ? '' : value)
            .replace(/[\s\u0000-\u001f\u007f-\u009f]+/g, '')
            .trim();
    }

    function isSafeUrl(value, kind) {
        const url = normalizeUrl(value);
        if (!url) {
            return true;
        }
        const match = /^([a-z][a-z0-9+.-]*):/i.exec(url);
        if (!match) {
            return true;
        }
        const scheme = match[1].toLowerCase();
        if (kind === 'src') {
            if (scheme === 'http' || scheme === 'https' || scheme === 'blob') {
                return true;
            }
            return scheme === 'data' &&
                /^data:(?:image\/(?:png|jpe?g|gif|webp|bmp|avif)|audio\/[a-z0-9.+-]+);base64,/i.test(url);
        }
        return scheme === 'http' || scheme === 'https' || scheme === 'mailto' || scheme === 'tel';
    }

    function readFile(file, callback) {
        const reader = new FileReader();
        reader.onload = function () {
            callback(String(reader.result || ''));
        };
        reader.readAsDataURL(file);
    }

    function normalizeFontTags(root) {
        root.querySelectorAll('font').forEach(function (font) {
            const span = document.createElement('span');
            const style = [];
            if (font.getAttribute('face')) {
                style.push('font-family:' + font.getAttribute('face'));
            }
            if (font.getAttribute('color')) {
                style.push('color:' + font.getAttribute('color'));
            }
            if (font.getAttribute('size')) {
                const sizes = { 1: 10, 2: 12, 3: 14, 4: 16, 5: 18, 6: 24, 7: 32 };
                style.push('font-size:' + (sizes[font.getAttribute('size')] || 16) + 'px');
            }
            if (style.length) {
                span.setAttribute('style', style.join(';'));
            }
            while (font.firstChild) {
                span.appendChild(font.firstChild);
            }
            font.parentNode.replaceChild(span, font);
        });
    }

    function scrubStyle(value) {
        const allowed = {
            'font-family': true, 'font-size': true, 'font-weight': true, 'font-style': true,
            'text-decoration': true, color: true,
            'background-color': true, 'text-align': true, width: true,
            height: true, filter: true, transform: true, 'object-fit': true,
            'margin-left': true, 'margin-right': true, 'clip-path': true
        };
        return String(value || '').split(';').map(function (part) {
            const index = part.indexOf(':');
            if (index < 0) {
                return '';
            }
            const name = part.slice(0, index).trim().toLowerCase();
            const val = part.slice(index + 1).trim();
            if (!allowed[name] || /expression\s*\(|url\s*\(/i.test(val)) {
                return '';
            }
            return name + ':' + val;
        }).filter(Boolean).join(';');
    }

    function cleanNode(root) {
        const allowed = new Set([
            'P', 'BR', 'H1', 'H2', 'H3', 'H4', 'STRONG', 'B', 'EM', 'I', 'U', 'S',
            'BLOCKQUOTE', 'UL', 'OL', 'LI', 'A', 'IMG', 'FIGURE', 'FIGCAPTION', 'STRIKE',
            'AUDIO', 'SOURCE', 'TABLE', 'THEAD', 'TBODY', 'TR', 'TH', 'TD',
            'CODE', 'PRE', 'SPAN', 'HR', 'BUTTON', 'INPUT', 'LABEL', 'DIV', 'FONT'
        ]);
        Array.from(root.querySelectorAll('*')).forEach(function (node) {
            if (!allowed.has(node.tagName)) {
                if (['SCRIPT', 'STYLE', 'IFRAME', 'OBJECT', 'EMBED', 'LINK', 'META', 'FORM'].indexOf(node.tagName) >= 0) {
                    node.remove();
                    return;
                }
                const fragment = document.createDocumentFragment();
                while (node.firstChild) {
                    fragment.appendChild(node.firstChild);
                }
                node.parentNode.replaceChild(fragment, node);
                return;
            }
            Array.from(node.attributes).forEach(function (attr) {
                const name = attr.name.toLowerCase();
                if (name.indexOf('on') === 0 || name === 'contenteditable' || name === 'spellcheck') {
                    node.removeAttribute(attr.name);
                    return;
                }
                if (name === 'srcset' || name === 'formaction' || name === 'action' || name === 'xlink:href') {
                    node.removeAttribute(attr.name);
                    return;
                }
                if ((name === 'href' || name === 'src') && !isSafeUrl(attr.value, name)) {
                    node.removeAttribute(attr.name);
                    return;
                }
                if (name === 'style') {
                    const style = scrubStyle(attr.value);
                    if (style) {
                        node.setAttribute('style', style);
                    } else {
                        node.removeAttribute('style');
                    }
                }
                if (name === 'class') {
                    node.classList.remove('is-selected');
                    if (!node.className) {
                        node.removeAttribute('class');
                    }
                }
            });
            if (node.tagName === 'INPUT' && node.getAttribute('type') !== 'checkbox') {
                node.remove();
            }
        });
        return root;
    }

    function sanitizeHTML(html) {
        const doc = new DOMParser().parseFromString(String(html || ''), 'text/html');
        cleanNode(doc.body);
        return doc.body.innerHTML;
    }

    function parseCsv(text) {
        const rows = [];
        let row = [];
        let cell = '';
        let quoted = false;
        const source = String(text || '').replace(/\r\n/g, '\n').replace(/\r/g, '\n');
        for (let index = 0; index < source.length; index += 1) {
            const char = source[index];
            if (quoted) {
                if (char === '"' && source[index + 1] === '"') {
                    cell += '"';
                    index += 1;
                } else if (char === '"') {
                    quoted = false;
                } else {
                    cell += char;
                }
            } else if (char === '"') {
                quoted = true;
            } else if (char === ',') {
                row.push(cell);
                cell = '';
            } else if (char === '\n') {
                row.push(cell);
                rows.push(row);
                row = [];
                cell = '';
            } else {
                cell += char;
            }
        }
        row.push(cell);
        if (row.length > 1 || row[0] !== '') {
            rows.push(row);
        }
        return rows.filter(function (item) {
            return item.some(function (value) { return value !== ''; });
        });
    }

    function firstText(node) {
        return String(node && node.textContent ? node.textContent : '').trim();
    }

    function mergeData(node, key, value) {
        if (!node || value == null || value === '') {
            return;
        }
        const current = node.getAttribute(key);
        if (!current) {
            node.setAttribute(key, value);
            return;
        }
        const parts = current.split(' ');
        String(value).split(' ').forEach(function (part) {
            if (part && parts.indexOf(part) < 0) {
                parts.push(part);
            }
        });
        node.setAttribute(key, parts.join(' '));
    }

    function annotateMetadata(root) {
        root.querySelectorAll('strong, b').forEach(function (node) {
            mergeData(node, 'data-nss-format', 'bold');
        });
        root.querySelectorAll('em, i:not([class])').forEach(function (node) {
            mergeData(node, 'data-nss-format', 'italic');
        });
        root.querySelectorAll('u').forEach(function (node) {
            mergeData(node, 'data-nss-format', 'underline');
        });
        root.querySelectorAll('s, del, strike').forEach(function (node) {
            mergeData(node, 'data-nss-format', 'strike');
        });
        root.querySelectorAll('span').forEach(function (span) {
            const style = span.style;
            const formats = [];
            const weight = style.fontWeight || '';
            if (weight === 'bold' || weight === 'bolder' || parseInt(weight, 10) >= 600) {
                formats.push('bold');
            }
            if (style.fontStyle === 'italic' || style.fontStyle === 'oblique') {
                formats.push('italic');
            }
            if (style.textDecorationLine.indexOf('underline') >= 0) {
                formats.push('underline');
            }
            if (style.textDecorationLine.indexOf('line-through') >= 0) {
                formats.push('strike');
            }
            if (formats.length) {
                mergeData(span, 'data-nss-format', formats.join(' '));
            }
            if (style.fontSize) {
                span.setAttribute('data-nss-font-size', String(Math.round(parseFloat(style.fontSize) || 0)));
            }
            if (style.fontFamily) {
                span.setAttribute('data-nss-font-family', style.fontFamily.replace(/["']/g, ''));
            }
            if (style.color) {
                span.setAttribute('data-nss-color', style.color);
            }
        });
        root.querySelectorAll('p,h1,h2,h3,h4,li,blockquote,td,th').forEach(function (block) {
            if (block.style && block.style.textAlign) {
                block.setAttribute('data-nss-align', block.style.textAlign);
            }
        });
        root.querySelectorAll('h1,h2,h3,h4,blockquote,ul,ol').forEach(function (block) {
            block.setAttribute('data-nss-block', block.tagName.toLowerCase());
        });
        root.querySelectorAll('img').forEach(function (image) {
            if (!image.hasAttribute('data-nss-width') && image.style.width) {
                image.setAttribute('data-nss-width', String(parseInt(image.style.width, 10) || 100));
            }
            if (!image.hasAttribute('data-nss-filter') && image.style.filter) {
                const filter = image.style.filter;
                const key = filter.indexOf('grayscale') >= 0 ? 'grayscale' :
                    filter.indexOf('sepia') >= 0 ? 'sepia' :
                    filter.indexOf('contrast') >= 0 ? 'contrast' :
                    filter.indexOf('saturate') >= 0 ? 'saturate' : 'none';
                image.setAttribute('data-nss-filter', key);
            }
            if (!image.hasAttribute('data-nss-flip-h') && /scaleX\(-1\)/.test(image.style.transform || '')) {
                image.setAttribute('data-nss-flip-h', 'true');
            }
            if (!image.hasAttribute('data-nss-flip-v') && /scaleY\(-1\)/.test(image.style.transform || '')) {
                image.setAttribute('data-nss-flip-v', 'true');
            }
        });
        return root;
    }

    function blockOf(root, node) {
        return closest(node, 'p,h1,h2,h3,h4,blockquote,li,pre', root) || root;
    }

    /* ------------------------------ Toolbar ------------------------------ */

    function ToolbarButton(editor, config) {
        this.editor = editor;
        this.config = config || {};
        this.el = null;
        this.active = false;
    }

    ToolbarButton.prototype.init = function () {
        const self = this;
        const config = this.config;
        const button = el('button', 'nss-editor__tool');
        button.type = 'button';
        button.title = config.title || config.name || '';
        button.setAttribute('aria-label', config.title || config.name || '工具');
        if (config.icon) {
            button.appendChild(el('i', 'fa-solid ' + config.icon));
        } else {
            button.textContent = config.text || config.name || '?';
        }
        button.addEventListener('mousedown', function (event) {
            event.preventDefault();
        });
        button.addEventListener('click', function (event) {
            event.preventDefault();
            self.onClick(event);
        });
        this.el = button;
        if (typeof config.init === 'function') {
            config.init.call(this, this.editor, this);
        }
        return button;
    };

    ToolbarButton.prototype.onClick = function () {
        if (typeof this.config.onClick === 'function') {
            this.config.onClick.call(this, this.editor, this);
            return;
        }
        if (this.config.command) {
            this.editor.exec(this.config.command, this.config.value);
        }
    };

    ToolbarButton.prototype.onSelectionChange = function () {
        if (typeof this.config.onSelectionChange === 'function') {
            this.config.onSelectionChange.call(this, this.editor, this);
            return;
        }
        if (this.config.active) {
            this.setActive(this.editor.query(this.config.active));
        }
    };

    ToolbarButton.prototype.setActive = function (active) {
        this.active = !!active;
        if (this.el) {
            this.el.classList.toggle('is-active', this.active);
            this.el.setAttribute('aria-pressed', this.active ? 'true' : 'false');
        }
    };

    ToolbarButton.prototype.destroy = function () {
        if (this.el && this.el.parentNode) {
            this.el.parentNode.removeChild(this.el);
        }
    };

    function ToggleButton(editor, config) {
        ToolbarButton.call(this, editor, config);
    }
    ToggleButton.prototype = Object.create(ToolbarButton.prototype);
    ToggleButton.prototype.constructor = ToggleButton;

    ToggleButton.prototype.onClick = function () {
        if (typeof this.config.onClick === 'function') {
            this.config.onClick.call(this, this.editor, this);
        } else if (this.config.command) {
            this.editor.exec(this.config.command, this.config.value);
        }
        this.onSelectionChange();
    };

    ToggleButton.prototype.onSelectionChange = function () {
        if (typeof this.config.isActive === 'function') {
            this.setActive(this.config.isActive(this.editor));
            return;
        }
        if (this.config.command) {
            this.setActive(this.editor.query(this.config.command));
        }
    };

    function SelectButton(editor, config) {
        ToolbarButton.call(this, editor, config);
    }
    SelectButton.prototype = Object.create(ToolbarButton.prototype);
    SelectButton.prototype.constructor = SelectButton;

    SelectButton.prototype.init = function () {
        const self = this;
        const config = this.config;
        const wrap = el('label', 'nss-editor__select-wrap');
        if (config.icon) {
            wrap.appendChild(el('i', 'fa-solid ' + config.icon + ' nss-editor__select-icon'));
        }
        const select = el('select', 'nss-editor__select');
        select.setAttribute('aria-label', config.title || config.name || '选择');
        (config.options || []).forEach(function (option) {
            const item = el('option', '', option.label);
            item.value = option.value;
            select.appendChild(item);
        });
        wrap.appendChild(select);
        this.el = wrap;
        this.select = select;
        select.addEventListener('change', function () {
            self.editor.focus();
            if (typeof config.onChange === 'function') {
                config.onChange.call(self, self.editor, select.value, self);
            } else if (config.command) {
                self.editor.exec(config.command, select.value);
            }
        });
        if (typeof config.init === 'function') {
            config.init.call(this, this.editor, this);
        }
        return wrap;
    };

    SelectButton.prototype.destroy = function () {
        if (this.el && this.el.parentNode) {
            this.el.parentNode.removeChild(this.el);
        }
    };

    function PopupButton(editor, config) {
        ToolbarButton.call(this, editor, config);
    }
    PopupButton.prototype = Object.create(ToolbarButton.prototype);
    PopupButton.prototype.constructor = PopupButton;

    PopupButton.prototype.init = function () {
        const self = this;
        const config = this.config;
        const button = el('button', 'nss-editor__tool nss-editor__tool--popup');
        button.type = 'button';
        button.title = config.title || config.name || '';
        button.setAttribute('aria-label', config.title || config.name || '工具');
        button.setAttribute('aria-haspopup', 'true');
        button.setAttribute('aria-expanded', 'false');
        if (config.icon) {
            button.appendChild(el('i', 'fa-solid ' + config.icon));
        } else {
            button.textContent = config.text || config.name || '?';
        }
        button.appendChild(el('i', 'fa-solid fa-caret-down nss-editor__caret'));
        button.addEventListener('mousedown', function (event) {
            event.preventDefault();
        });
        button.addEventListener('click', function (event) {
            event.preventDefault();
            event.stopPropagation();
            if (self.editor.popoverButton === self) {
                self.editor.closePopover();
            } else {
                self.open();
            }
        });
        this.el = button;
        if (typeof config.init === 'function') {
            config.init.call(this, this.editor, this);
        }
        return button;
    };

    PopupButton.prototype.open = function () {
        const self = this;
        const editor = this.editor;
        editor.closePopover();
        editor.focus();
        const popover = el('div', 'nss-editor__popover');
        popover.setAttribute('role', 'dialog');
        popover.setAttribute('aria-label', this.config.title || '编辑器工具');
        popover.addEventListener('click', function (event) { event.stopPropagation(); });
        popover.addEventListener('mousedown', function (event) { event.stopPropagation(); });
        editor.root.appendChild(popover);
        editor.popover = popover;
        editor.popoverButton = this;
        this.el.setAttribute('aria-expanded', 'true');
        const content = el('div', 'nss-editor__popover-body');
        popover.appendChild(content);
        if (typeof this.config.render === 'function') {
            this.config.render.call(this, content, editor, this);
        } else if (this.config.html) {
            content.innerHTML = this.config.html;
        }
        this.position();
        const close = function (event) {
            if (!popover.contains(event.target) && !self.el.contains(event.target)) {
                editor.closePopover();
            }
        };
        setTimeout(function () {
            document.addEventListener('click', close);
            editor._popoverOutside = close;
        }, 0);
    };

    PopupButton.prototype.position = function () {
        const editor = this.editor;
        const popover = editor.popover;
        if (!popover || !this.el) {
            return;
        }
        const editorRect = editor.root.getBoundingClientRect();
        const buttonRect = this.el.getBoundingClientRect();
        const width = Math.min(320, Math.max(220, editor.root.clientWidth - 16));
        popover.style.width = width + 'px';
        let left = buttonRect.left - editorRect.left;
        if (left + width > editor.root.clientWidth - 8) {
            left = Math.max(8, editor.root.clientWidth - width - 8);
        }
        popover.style.left = left + 'px';
        popover.style.top = (buttonRect.bottom - editorRect.top + 6) + 'px';
    };

    /* ------------------------------- Editor ------------------------------- */

    function Editor(root, options) {
        this.root = typeof root === 'string' ? document.querySelector(root) : root;
        if (!this.root) {
            throw new Error('编辑器根节点不存在');
        }
        this.options = options || {};
        this.content = this.root.querySelector('.nss-editor__content');
        this.toolbar = this.root.querySelector('.nss-editor__toolbar');
        this.status = this.root.querySelector('.nss-editor__status');
        this.output = this.root.querySelector('[data-editor-html]');
        this.buttons = [];
        this.handlers = {};
        this.savedRange = null;
        this.popover = null;
        this.popoverButton = null;
        this.imageTools = null;
        this.actions = Object.assign({}, Editor.actions, this.options.actions || {});
    }

    Editor.actions = {};

    Editor.prototype.init = function () {
        const self = this;
        if (!this.content) {
            throw new Error('编辑器缺少内容区');
        }
        this.root.classList.add('nss-editor--ready');
        this.root.style.position = this.root.style.position || 'relative';
        this.content.setAttribute('contenteditable', 'true');
        this.buildToolbar();
        this.content.addEventListener('input', function () {
            self.cleanEditorFormatting();
            self.emit('change', self.getHTML());
        });
        this.content.addEventListener('paste', function (event) {
            self.handlePaste(event);
        });
        this.content.addEventListener('click', function (event) {
            self.handleContentClick(event);
        });
        document.addEventListener('selectionchange', function () {
            self.handleSelectionChange();
        });
        this.root.addEventListener('mousedown', function (event) {
            if (!event.target.closest('.nss-editor__tool, .nss-editor__select-wrap, .nss-editor__popover, .nss-editor__image-tools')) {
                self.closePopover();
                self.hideImageTools();
            }
        });
        this.emit('change', this.getHTML());
        this.updateStatus();
        return this;
    };

    Editor.prototype.buildToolbar = function () {
        const self = this;
        if (!this.toolbar) {
            return;
        }
        this.toolbar.textContent = '';
        (this.options.toolbar || editorToolbar()).forEach(function (config) {
            if (config.type === 'separator') {
                self.toolbar.appendChild(el('span', 'nss-editor__separator'));
                return;
            }
            self.addButton(config);
        });
    };

    Editor.prototype.addButton = function (config) {
        let Ctor = ToolbarButton;
        if (config.type === 'toggle') {
            Ctor = ToggleButton;
        } else if (config.type === 'select') {
            Ctor = SelectButton;
        } else if (config.type === 'popup') {
            Ctor = PopupButton;
        }
        const button = new Ctor(this, config);
        const node = button.init();
        if (this.toolbar && node) {
            this.toolbar.appendChild(node);
        }
        this.buttons.push(button);
        this.on('selectionchange', function () {
            button.onSelectionChange();
        });
        return button;
    };

    Editor.prototype.on = function (name, handler) {
        this.handlers[name] = this.handlers[name] || [];
        this.handlers[name].push(handler);
        return function () {
            const list = this.handlers[name] || [];
            const index = list.indexOf(handler);
            if (index >= 0) {
                list.splice(index, 1);
            }
        }.bind(this);
    };

    Editor.prototype.emit = function (name, value) {
        (this.handlers[name] || []).forEach(function (handler) {
            handler(value);
        });
    };

    Editor.prototype.focus = function () {
        const activeSelection = window.getSelection();
        if (activeSelection && activeSelection.rangeCount) {
            const activeRange = activeSelection.getRangeAt(0);
            if (this.content.contains(activeRange.commonAncestorContainer)) {
                this.savedRange = activeRange.cloneRange();
            }
        }
        this.restoreSelection();
        if (document.activeElement !== this.content) {
            this.content.focus();
        }
        if (!this.savedRange || !this.content.contains(this.savedRange.commonAncestorContainer)) {
            const range = document.createRange();
            range.selectNodeContents(this.content);
            range.collapse(false);
            const selection = window.getSelection();
            if (selection) {
                selection.removeAllRanges();
                selection.addRange(range);
                this.savedRange = range.cloneRange();
            }
        }
    };

    Editor.prototype.saveSelection = function () {
        const selection = window.getSelection();
        if (!selection || !selection.rangeCount) {
            return null;
        }
        const range = selection.getRangeAt(0);
        if (!this.content.contains(range.commonAncestorContainer)) {
            return null;
        }
        this.savedRange = range.cloneRange();
        return this.savedRange;
    };

    Editor.prototype.restoreSelection = function () {
        if (!this.savedRange || !this.content.contains(this.savedRange.commonAncestorContainer)) {
            return;
        }
        const selection = window.getSelection();
        if (!selection) {
            return;
        }
        selection.removeAllRanges();
        selection.addRange(this.savedRange);
    };

    Editor.prototype.handleSelectionChange = function () {
        const selection = window.getSelection();
        if (!selection || !selection.rangeCount) {
            return;
        }
        const range = selection.getRangeAt(0);
        if (!this.content.contains(range.commonAncestorContainer)) {
            return;
        }
        this.savedRange = range.cloneRange();
        this.emit('selectionchange', {
            range: this.savedRange,
            block: this.currentBlock(),
            editor: this
        });
    };

    Editor.prototype.currentBlock = function () {
        const selection = window.getSelection();
        if (!selection || !selection.rangeCount) {
            return null;
        }
        return blockOf(this.content, selection.getRangeAt(0).startContainer);
    };

    Editor.prototype.query = function (command) {
        try {
            return document.queryCommandState(command);
        } catch (error) {
            return false;
        }
    };

    Editor.prototype.exec = function (command, value) {
        this.focus();
        document.execCommand('styleWithCSS', false, true);
        document.execCommand(command, false, value == null ? null : value);
        normalizeFontTags(this.content);
        annotateMetadata(this.content);
        this.saveSelection();
        this.emit('change', this.getHTML());
        this.updateStatus();
    };

    Editor.prototype.toggleBlock = function (tag) {
        const block = this.currentBlock();
        const current = block && block !== this.content ? block.tagName.toLowerCase() : '';
        if (current === tag.toLowerCase()) {
            this.exec('formatBlock', '<p>');
        } else {
            this.exec('formatBlock', '<' + tag + '>');
        }
    };

    Editor.prototype.insertHTML = function (html) {
        const safe = sanitizeHTML(html);
        const holder = document.createElement('div');
        holder.innerHTML = safe;
        const first = holder.firstElementChild;
        const blockTags = ['P', 'FIGURE', 'TABLE', 'DIV', 'H1', 'H2', 'H3', 'H4', 'BLOCKQUOTE', 'UL', 'OL', 'AUDIO'];
        if (first && blockTags.indexOf(first.tagName) >= 0) {
            this.focus();
            let block = this.currentBlock();
            if (block && block.tagName === 'LI') {
                block = block.parentNode;
            }
            const fragment = document.createDocumentFragment();
            while (holder.firstChild) {
                fragment.appendChild(holder.firstChild);
            }
            if (block && block !== this.content && block.parentNode) {
                block.parentNode.insertBefore(fragment, block.nextSibling);
            } else {
                this.content.appendChild(fragment);
            }
            normalizeFontTags(this.content);
            annotateMetadata(this.content);
            this.saveSelection();
            this.emit('change', this.getHTML());
            this.updateStatus();
            return;
        }
        this.focus();
        document.execCommand('insertHTML', false, safe);
        normalizeFontTags(this.content);
        annotateMetadata(this.content);
        this.saveSelection();
        this.emit('change', this.getHTML());
        this.updateStatus();
    };

    Editor.prototype.insertText = function (text) {
        this.focus();
        document.execCommand('insertText', false, text);
        this.saveSelection();
        this.emit('change', this.getHTML());
    };

    Editor.prototype.formatBlock = function (tag) {
        this.exec('formatBlock', '<' + tag + '>');
    };

    Editor.prototype.applyFontFamily = function (family) {
        this.exec('fontName', family);
        normalizeFontTags(this.content);
    };

    Editor.prototype.applyFontSize = function (size) {
        const map = { 12: '1', 14: '2', 16: '3', 18: '4', 24: '5', 32: '6', 48: '7' };
        this.focus();
        document.execCommand('styleWithCSS', false, true);
        document.execCommand('fontSize', false, map[size] || '3');
        this.content.querySelectorAll('font[size]').forEach(function (font) {
            const span = document.createElement('span');
            span.style.fontSize = size + 'px';
            while (font.firstChild) {
                span.appendChild(font.firstChild);
            }
            font.parentNode.replaceChild(span, font);
        });
        const keywordSizes = {
            'xx-small': 9, 'x-small': 10, small: 13, medium: 16,
            large: 18, 'x-large': 24, 'xx-large': 32, 'xxx-large': 48
        };
        this.content.querySelectorAll('[style*="font-size"]').forEach(function (node) {
            const value = node.style.fontSize;
            if (keywordSizes[value]) {
                node.style.fontSize = keywordSizes[value] + 'px';
            }
        });
        this.saveSelection();
        this.emit('change', this.getHTML());
        this.updateStatus();
    };

    Editor.prototype.applyColor = function (color) {
        this.exec('foreColor', color);
    };

    Editor.prototype.handlePaste = function (event) {
        event.preventDefault();
        const clipboard = event.clipboardData;
        if (!clipboard) {
            return;
        }
        const html = clipboard.getData('text/html');
        const text = clipboard.getData('text/plain');
        if (html) {
            this.insertHTML(html);
        } else if (text) {
            this.insertText(text);
        }
    };

    Editor.prototype.handleContentClick = function (event) {
        const actionTarget = closest(event.target, '[data-nss-action]', this.content);
        if (actionTarget) {
            const name = actionTarget.getAttribute('data-nss-action');
            const action = this.actions[name];
            if (action) {
                if (actionTarget.tagName !== 'INPUT') {
                    event.preventDefault();
                }
                (typeof action === 'function' ? action : action.run)(this, actionTarget, event);
            }
        }
        const image = event.target.closest('img');
        if (image) {
            this.selectImage(image);
            this.openImageDialog(image);
        } else if (!event.target.closest('.nss-editor__image-tools')) {
            this.clearImageSelection();
            this.hideImageTools();
        }
    };

    Editor.prototype.cleanEditorFormatting = function () {
        this.content.querySelectorAll('div').forEach(function (div) {
            if (div.children.length === 0 && !div.textContent.trim()) {
                div.remove();
            }
        });
    };

    Editor.prototype.getHTML = function () {
        const clone = this.content.cloneNode(true);
        cleanNode(clone);
        normalizeFontTags(clone);
        annotateMetadata(clone);
        return clone.innerHTML.trim();
    };

    Editor.prototype.setHTML = function (html) {
        const safe = sanitizeHTML(html);
        this.content.innerHTML = safe;
        annotateMetadata(this.content);
        this.emit('change', this.getHTML());
        this.updateStatus();
    };

    Editor.prototype.getText = function () {
        return this.content.textContent.replace(/\u200b/g, '').trim();
    };

    Editor.prototype.updateStatus = function () {
        const count = this.getText().length;
        const target = this.root.querySelector('[data-editor-count]');
        if (target) {
            target.textContent = count + ' 字';
        }
        const output = this.output || this.root.querySelector('[data-editor-html]');
        if (output) {
            output.textContent = this.getHTML();
        }
    };

    Editor.prototype.closePopover = function () {
        if (this._popoverOutside) {
            document.removeEventListener('click', this._popoverOutside);
            this._popoverOutside = null;
        }
        if (this.popover && this.popover.parentNode) {
            this.popover.parentNode.removeChild(this.popover);
        }
        if (this.popoverButton && this.popoverButton.el) {
            this.popoverButton.el.setAttribute('aria-expanded', 'false');
        }
        this.popover = null;
        this.popoverButton = null;
    };

    /* ---------------------------- Image dialog ---------------------------- */

    Editor.prototype.selectImage = function (image) {
        this.clearImageSelection();
        this.selectedImage = image;
        image.classList.add('is-selected');
    };

    Editor.prototype.clearImageSelection = function () {
        this.content.querySelectorAll('img.is-selected').forEach(function (image) {
            image.classList.remove('is-selected');
        });
        this.selectedImage = null;
    };

    Editor.prototype.openImageDialog = function (image) {
        const self = this;
        if (this.imageDialog) {
            this.imageDialog.close();
            this.imageDialog = null;
        }
        const wrapper = el('div', 'nss-editor-image-dialog');
        const previewWrap = el('div', 'nss-editor-image-dialog__preview');
        const preview = image.cloneNode(true);
        preview.removeAttribute('style');
        preview.classList.remove('is-selected');
        preview.style.maxWidth = '100%';
        previewWrap.appendChild(preview);
        wrapper.appendChild(previewWrap);

        const controls = el('div', 'nss-editor-image-dialog__controls');
        const width = el('input', 'nss-input');
        width.type = 'range';
        width.min = '20';
        width.max = '100';
        width.value = String(parseInt(image.getAttribute('data-nss-width') || image.style.width, 10) || 100);
        const widthValue = el('span', 'nss-editor-image-dialog__value', width.value + '%');
        const widthField = el('label', 'nss-editor-image-dialog__field');
        widthField.appendChild(el('span', '', '尺寸（宽度）'));
        widthField.appendChild(width);
        widthField.appendChild(widthValue);
        controls.appendChild(widthField);

        const filterMap = {
            none: '',
            grayscale: 'grayscale(1)',
            sepia: 'sepia(0.8)',
            contrast: 'contrast(1.4)',
            saturate: 'saturate(1.6)'
        };
        const filter = el('select', 'nss-select');
        [['none', '原图'], ['grayscale', '灰度'], ['sepia', '复古'], ['contrast', '高对比'], ['saturate', '鲜艳']].forEach(function (item) {
            const option = el('option', '', item[1]);
            option.value = item[0];
            filter.appendChild(option);
        });
        let filterKey = image.getAttribute('data-nss-filter') || '';
        if (!filterKey) {
            filterKey = (image.style.filter || '').indexOf('grayscale') >= 0 ? 'grayscale' :
                (image.style.filter || '').indexOf('sepia') >= 0 ? 'sepia' :
                (image.style.filter || '').indexOf('contrast') >= 0 ? 'contrast' :
                (image.style.filter || '').indexOf('saturate') >= 0 ? 'saturate' : 'none';
        }
        filter.value = filterKey;
        const filterField = el('label', 'nss-editor-image-dialog__field');
        filterField.appendChild(el('span', '', '滤镜'));
        filterField.appendChild(filter);
        controls.appendChild(filterField);

        const flipH = el('input');
        flipH.type = 'checkbox';
        flipH.checked = image.getAttribute('data-nss-flip-h') === 'true' || /scaleX\(-1\)/.test(image.style.transform || '');
        const flipHField = el('label', 'nss-editor-image-dialog__check');
        flipHField.appendChild(flipH);
        flipHField.appendChild(el('span', '', '左右镜像'));
        controls.appendChild(flipHField);

        const flipV = el('input');
        flipV.type = 'checkbox';
        flipV.checked = image.getAttribute('data-nss-flip-v') === 'true' || /scaleY\(-1\)/.test(image.style.transform || '');
        const flipVField = el('label', 'nss-editor-image-dialog__check');
        flipVField.appendChild(flipV);
        flipVField.appendChild(el('span', '', '上下翻转'));
        controls.appendChild(flipVField);

        const cropTitle = el('div', 'nss-editor-image-dialog__subtitle', '裁剪');
        controls.appendChild(cropTitle);
        const cropValues = { top: 0, right: 0, bottom: 0, left: 0 };
        const savedCrop = (image.getAttribute('data-nss-crop') || '').split(',').map(function (value) {
            return Number(value) || 0;
        });
        ['top', 'right', 'bottom', 'left'].forEach(function (key, index) {
            cropValues[key] = savedCrop[index] || 0;
        });
        const cropFields = el('div', 'nss-editor-image-dialog__crop');
        [['top', '上'], ['right', '右'], ['bottom', '下'], ['left', '左']].forEach(function (item) {
            const field = el('label', 'nss-editor-crop__field');
            field.appendChild(el('span', '', item[1]));
            const range = el('input', 'nss-editor-crop__range');
            range.type = 'range';
            range.min = '0';
            range.max = '40';
            range.value = String(cropValues[item[0]] || 0);
            range.addEventListener('input', function () {
                cropValues[item[0]] = Number(range.value);
                refreshPreview();
            });
            field.appendChild(range);
            cropFields.appendChild(field);
        });
        controls.appendChild(cropFields);
        wrapper.appendChild(controls);

        const refreshPreview = function () {
            preview.style.width = width.value + '%';
            preview.style.filter = filterMap[filter.value] || '';
            preview.style.transform = ((flipH.checked ? 'scaleX(-1) ' : '') + (flipV.checked ? 'scaleY(-1)' : '')).trim();
            preview.style.clipPath = 'inset(' + cropValues.top + '% ' + cropValues.right + '% ' +
                cropValues.bottom + '% ' + cropValues.left + '%)';
        };
        width.addEventListener('input', function () {
            widthValue.textContent = width.value + '%';
            refreshPreview();
        });
        filter.addEventListener('change', refreshPreview);
        flipH.addEventListener('change', refreshPreview);
        flipV.addEventListener('change', refreshPreview);
        refreshPreview();

        const apply = function (overlay) {
            image.setAttribute('data-nss-width', width.value);
            image.setAttribute('data-nss-filter', filter.value);
            image.setAttribute('data-nss-flip-h', flipH.checked ? 'true' : 'false');
            image.setAttribute('data-nss-flip-v', flipV.checked ? 'true' : 'false');
            image.setAttribute('data-nss-crop', [cropValues.top, cropValues.right, cropValues.bottom, cropValues.left].join(','));
            image.style.width = width.value + '%';
            image.style.filter = filterMap[filter.value] || '';
            image.style.transform = ((flipH.checked ? 'scaleX(-1) ' : '') + (flipV.checked ? 'scaleY(-1)' : '')).trim();
            const cropped = cropValues.top || cropValues.right || cropValues.bottom || cropValues.left;
            if (!cropped) {
                self.emit('change', self.getHTML());
                overlay.close();
                return;
            }
            const cssCrop = function () {
                image.setAttribute('data-nss-cropped', 'visual');
                image.style.clipPath = 'inset(' + cropValues.top + '% ' + cropValues.right + '% ' +
                    cropValues.bottom + '% ' + cropValues.left + '%)';
                if (image.parentElement && image.parentElement.classList.contains('nss-editor__figure')) {
                    image.parentElement.style.overflow = 'hidden';
                }
                self.emit('change', self.getHTML());
                if (nss.toast) {
                    nss.toast.info('跨域图片已使用视觉裁剪；上传本地图片可裁剪成新图片。');
                }
                overlay.close();
            };
            const img = new Image();
            img.crossOrigin = 'anonymous';
            img.onload = function () {
                try {
                    const x = Math.round(img.naturalWidth * cropValues.left / 100);
                    const y = Math.round(img.naturalHeight * cropValues.top / 100);
                    const w = Math.max(1, Math.round(img.naturalWidth * (100 - cropValues.left - cropValues.right) / 100));
                    const h = Math.max(1, Math.round(img.naturalHeight * (100 - cropValues.top - cropValues.bottom) / 100));
                    const canvas = document.createElement('canvas');
                    canvas.width = w;
                    canvas.height = h;
                    canvas.getContext('2d').drawImage(img, x, y, w, h, 0, 0, w, h);
                    image.src = canvas.toDataURL('image/png');
                    image.setAttribute('data-nss-cropped', 'canvas');
                    image.setAttribute('data-nss-crop', '0,0,0,0');
                    image.style.width = width.value + '%';
                    image.style.clipPath = '';
                    self.emit('change', self.getHTML());
                    overlay.close();
                } catch (error) {
                    cssCrop();
                }
            };
            img.onerror = cssCrop;
            img.src = image.src;
        };

        this.imageDialog = nss.dialog.create({
            title: '图片属性',
            size: 'lg',
            node: wrapper,
            buttons: [
                {
                    text: '删除图片',
                    variant: 'danger',
                    onClick: function (overlay) {
                        image.remove();
                        self.clearImageSelection();
                        self.emit('change', self.getHTML());
                        overlay.close();
                        return false;
                    }
                },
                { text: '取消', value: null },
                {
                    text: '应用',
                    variant: 'primary',
                    onClick: function (overlay) {
                        apply(overlay);
                        return false;
                    }
                }
            ]
        });
        this.imageDialog.open();
    };

    /* ---------------------------- Image tools ---------------------------- */

    Editor.prototype.showImageTools = function (image) {
        const self = this;
        this.hideImageTools();
        const tools = el('div', 'nss-editor__image-tools');
        const width = el('input', 'nss-editor__image-width');
        width.type = 'range';
        width.min = '20';
        width.max = '100';
        width.value = String(parseInt(image.getAttribute('data-nss-width') || image.style.width, 10) || 100);
        width.title = '图片宽度';
        tools.appendChild(width);
        const label = el('span', 'nss-editor__image-tools-label', width.value + '%');
        tools.appendChild(label);
        width.addEventListener('input', function () {
            image.style.width = width.value + '%';
            label.textContent = width.value + '%';
            self.emit('change', self.getHTML());
        });
        const add = function (icon, title, handler) {
            const button = el('button', 'nss-editor__tool');
            button.type = 'button';
            button.title = title;
            button.appendChild(el('i', 'fa-solid ' + icon));
            button.addEventListener('click', function (event) {
                event.preventDefault();
                handler();
            });
            tools.appendChild(button);
        };
        add('fa-arrows-left-right', '水平翻转', function () {
            image.style.transform = image.style.transform === 'scaleX(-1)' ? '' : 'scaleX(-1)';
            self.emit('change', self.getHTML());
        });
        add('fa-arrows-up-down', '垂直翻转', function () {
            image.style.transform = image.style.transform === 'scaleY(-1)' ? '' : 'scaleY(-1)';
            self.emit('change', self.getHTML());
        });
        add('fa-crop-simple', '裁剪', function () {
            self.openCropDialog(image);
        });
        add('fa-trash', '删除图片', function () {
            image.remove();
            self.hideImageTools();
            self.emit('change', self.getHTML());
        });
        const filter = el('select', 'nss-editor__image-filter');
        [['none', '原图'], ['grayscale(1)', '黑白'], ['sepia(0.8)', '复古'], ['contrast(1.4)', '高对比'], ['saturate(1.6)', '鲜艳']].forEach(function (item) {
            const option = el('option', '', item[1]);
            option.value = item[0];
            filter.appendChild(option);
        });
        filter.value = image.style.filter || 'none';
        filter.addEventListener('change', function () {
            image.style.filter = filter.value === 'none' ? '' : filter.value;
            self.emit('change', self.getHTML());
        });
        tools.appendChild(filter);
        const editorRect = this.root.getBoundingClientRect();
        const imageRect = image.getBoundingClientRect();
        tools.style.left = Math.min(Math.max(8, imageRect.left - editorRect.left), this.root.clientWidth - 280) + 'px';
        tools.style.top = (imageRect.bottom - editorRect.top + 6) + 'px';
        this.root.appendChild(tools);
        this.imageTools = tools;
        this.selectedImage = image;
    };

    Editor.prototype.hideImageTools = function () {
        if (this.imageTools && this.imageTools.parentNode) {
            this.imageTools.parentNode.removeChild(this.imageTools);
        }
        this.imageTools = null;
        this.selectedImage = null;
    };

    Editor.prototype.openCropDialog = function (image) {
        const self = this;
        const wrapper = el('div', 'nss-editor-crop');
        const preview = el('div', 'nss-editor-crop__preview');
        const clone = image.cloneNode(true);
        clone.removeAttribute('style');
        clone.style.maxWidth = '100%';
        preview.appendChild(clone);
        wrapper.appendChild(preview);
        const values = { top: 0, right: 0, bottom: 0, left: 0 };
        [['top', '上'], ['right', '右'], ['bottom', '下'], ['left', '左']].forEach(function (item) {
            const field = el('label', 'nss-editor-crop__field');
            field.appendChild(el('span', '', item[1]));
            const input = el('input', 'nss-editor-crop__range');
            input.type = 'range';
            input.min = '0';
            input.max = '40';
            input.value = '0';
            input.addEventListener('input', function () {
                values[item[0]] = Number(input.value);
                clone.style.clipPath = 'inset(' + values.top + '% ' + values.right + '% ' + values.bottom + '% ' + values.left + '%)';
            });
            field.appendChild(input);
            wrapper.appendChild(field);
        });
        nss.dialog.create({
            title: '裁剪图片',
            size: 'lg',
            node: wrapper,
            buttons: [
                { text: '取消', value: null },
                {
                    text: '应用裁剪',
                    variant: 'primary',
                    onClick: function (overlay) {
                        const img = new Image();
                        img.onload = function () {
                            const x = Math.round(img.naturalWidth * values.left / 100);
                            const y = Math.round(img.naturalHeight * values.top / 100);
                            const w = Math.max(1, Math.round(img.naturalWidth * (100 - values.left - values.right) / 100));
                            const h = Math.max(1, Math.round(img.naturalHeight * (100 - values.top - values.bottom) / 100));
                            const canvas = document.createElement('canvas');
                            canvas.width = w;
                            canvas.height = h;
                            canvas.getContext('2d').drawImage(img, x, y, w, h, 0, 0, w, h);
                            image.src = canvas.toDataURL('image/png');
                            image.style.width = '';
                            self.emit('change', self.getHTML());
                            overlay.close();
                        };
                        img.src = image.src;
                        return false;
                    }
                }
            ]
        }).open();
    };

    /* --------------------------- Popup renderers --------------------------- */

    function field(label, input) {
        const wrap = el('label', 'nss-editor__field');
        wrap.appendChild(el('span', '', label));
        wrap.appendChild(input);
        return wrap;
    }

    function actionSelect() {
        const select = el('select', 'nss-select');
        const options = [['', '无动作']].concat(Object.keys(Editor.actions).map(function (key) {
            return [key, Editor.actions[key].label || key];
        }));
        options.forEach(function (item) {
            const option = el('option', '', item[1]);
            option.value = item[0];
            select.appendChild(option);
        });
        return select;
    }

    function closeButton(popover, editor) {
        const row = el('div', 'nss-editor__popover-actions');
        const cancel = el('button', 'nss-btn nss-btn--sm', '取消');
        cancel.type = 'button';
        cancel.addEventListener('click', function () { editor.closePopover(); });
        row.appendChild(cancel);
        popover.appendChild(row);
        return row;
    }

    function renderColor(popover, editor) {
        const colors = ['#111827', '#374151', '#6b7280', '#dc2626', '#ea580c', '#ca8a04', '#16a34a', '#0891b2', '#2563eb', '#7c3aed', '#db2777', '#ffffff'];
        const grid = el('div', 'nss-editor__colors');
        colors.forEach(function (color) {
            const button = el('button', 'nss-editor__color');
            button.type = 'button';
            button.style.background = color;
            button.title = color;
            button.setAttribute('aria-label', color);
            button.addEventListener('click', function () {
                editor.applyColor(color);
                editor.closePopover();
            });
            grid.appendChild(button);
        });
        popover.appendChild(grid);
    }

    function renderLink(popover, editor) {
        const text = el('input', 'nss-input');
        text.placeholder = '链接文字';
        text.value = firstText(window.getSelection() ? window.getSelection().toString() : '');
        const url = el('input', 'nss-input');
        url.placeholder = 'https://…';
        url.value = 'https://';
        const action = actionSelect();
        popover.appendChild(field('文字', text));
        popover.appendChild(field('地址', url));
        popover.appendChild(field('点击动作', action));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入链接');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const label = text.value.trim() || url.value.trim();
            const href = isSafeUrl(url.value, 'href') ? url.value.trim() : '#';
            const data = action.value ? ' data-nss-action="' + escapeAttr(action.value) + '"' : '';
            editor.insertHTML('<a href="' + escapeAttr(href) + '" data-nss-widget="link"' + data + '>' + escapeHtml(label) + '</a>');
            editor.closePopover();
        });
        row.appendChild(insert);
    }

    function renderImage(popover, editor) {
        const url = el('input', 'nss-input');
        url.placeholder = 'https://… 或选择文件';
        const file = el('input', 'nss-input');
        file.type = 'file';
        file.accept = 'image/*';
        const width = el('input', 'nss-input');
        width.type = 'number';
        width.min = '20';
        width.max = '100';
        width.value = '100';
        popover.appendChild(field('图片地址', url));
        popover.appendChild(field('上传图片', file));
        popover.appendChild(field('宽度 %', width));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入图片');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const widthValue = Math.min(100, Math.max(20, Number(width.value) || 100));
            const insertImage = function (src) {
                if (!src) {
                    return;
                }
                editor.insertHTML('<figure class="nss-editor__figure" data-nss-image="true" style="width:' + widthValue + '%">' +
                    '<img src="' + escapeAttr(src) + '" alt="" data-nss-width="' + widthValue + '" data-nss-filter="none" data-nss-flip-h="false" data-nss-flip-v="false" style="width:100%">' +
                    '</figure><p><br></p>');
                editor.closePopover();
            };
            if (file.files && file.files[0]) {
                readFile(file.files[0], insertImage);
            } else {
                insertImage(isSafeUrl(url.value, 'src') ? url.value.trim() : '');
            }
        });
        row.appendChild(insert);
    }

    function renderAudio(popover, editor) {
        const url = el('input', 'nss-input');
        url.placeholder = '音频地址';
        const file = el('input', 'nss-input');
        file.type = 'file';
        file.accept = 'audio/*';
        popover.appendChild(field('音频地址', url));
        popover.appendChild(field('上传音频', file));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入音频');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const insertAudio = function (src) {
                if (!src) {
                    return;
                }
                editor.insertHTML('<figure class="nss-editor__audio" data-nss-media="audio"><audio controls src="' + escapeAttr(src) + '"></audio></figure><p><br></p>');
                editor.closePopover();
            };
            if (file.files && file.files[0]) {
                readFile(file.files[0], insertAudio);
            } else {
                insertAudio(isSafeUrl(url.value, 'src') ? url.value.trim() : '');
            }
        });
        row.appendChild(insert);
    }

    function renderCsv(popover, editor) {
        const textarea = el('textarea', 'nss-textarea');
        textarea.rows = 6;
        textarea.placeholder = '姓名,角色,状态\n何超,DEV,进行中';
        const file = el('input', 'nss-input');
        file.type = 'file';
        file.accept = '.csv,text/csv';
        file.addEventListener('change', function () {
            if (file.files && file.files[0]) {
                const reader = new FileReader();
                reader.onload = function () { textarea.value = String(reader.result || ''); };
                reader.readAsText(file.files[0]);
            }
        });
        popover.appendChild(field('CSV 内容', textarea));
        popover.appendChild(field('选择 CSV 文件', file));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入表格');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const rows = parseCsv(textarea.value);
            if (!rows.length) {
                return;
            }
            const table = document.createElement('table');
            table.className = 'nss-table';
            table.setAttribute('data-nss-table', 'csv');
            const thead = document.createElement('thead');
            const head = document.createElement('tr');
            rows[0].forEach(function (cell) { head.appendChild(el('th', '', cell)); });
            thead.appendChild(head);
            table.appendChild(thead);
            const tbody = document.createElement('tbody');
            rows.slice(1).forEach(function (cells) {
                const tr = document.createElement('tr');
                cells.forEach(function (cell) { tr.appendChild(el('td', '', cell)); });
                tbody.appendChild(tr);
            });
            table.appendChild(tbody);
            editor.insertHTML(table.outerHTML + '<p><br></p>');
            editor.closePopover();
        });
        row.appendChild(insert);
    }

    function iconNames() {
        return [
            'fa-user', 'fa-users', 'fa-house', 'fa-gear', 'fa-bell', 'fa-search',
            'fa-check', 'fa-xmark', 'fa-plus', 'fa-minus', 'fa-arrow-right',
            'fa-arrow-left', 'fa-download', 'fa-upload', 'fa-file-lines', 'fa-folder',
            'fa-calendar', 'fa-clock', 'fa-envelope', 'fa-phone', 'fa-link',
            'fa-chart-column', 'fa-diagram-project', 'fa-shield-halved'
        ];
    }

    function renderIcon(popover, editor) {
        const grid = el('div', 'nss-editor__icons');
        iconNames().forEach(function (name) {
            const button = el('button', 'nss-editor__icon');
            button.type = 'button';
            button.title = name;
            button.appendChild(el('i', 'fa-solid ' + name));
            button.addEventListener('click', function () {
                editor.insertHTML('<i class="fa-solid ' + name + '" data-nss-icon="' + name + '" aria-hidden="true"></i>');
                editor.closePopover();
            });
            grid.appendChild(button);
        });
        popover.appendChild(grid);
    }

    function renderUnicode(popover, editor) {
        const chars = ['←', '→', '↑', '↓', '✓', '✕', '★', '☆', '•', '—', '…', '±', '×', '÷', '≤', '≥', '≠', '∞', '©', '®', '™', '€', '¥', '§', '¶', 'α', 'β', 'γ', 'Δ', 'λ', 'π', 'Ω'];
        const grid = el('div', 'nss-editor__unicode');
        chars.forEach(function (char) {
            const button = el('button', 'nss-editor__char', char);
            button.type = 'button';
            button.addEventListener('click', function () {
                editor.insertHTML('<span data-nss-unicode="' + escapeAttr(char) + '">' + escapeHtml(char) + '</span>');
                editor.closePopover();
            });
            grid.appendChild(button);
        });
        popover.appendChild(grid);
    }

    function renderButton(popover, editor) {
        const text = el('input', 'nss-input');
        text.value = '执行动作';
        const action = actionSelect();
        const variant = el('select', 'nss-select');
        [['nss-btn--primary', '主要'], ['', '普通'], ['nss-btn--danger', '危险']].forEach(function (item) {
            const option = el('option', '', item[1]);
            option.value = item[0];
            variant.appendChild(option);
        });
        popover.appendChild(field('按钮文字', text));
        popover.appendChild(field('点击动作', action));
        popover.appendChild(field('样式', variant));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入按钮');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const data = action.value ? ' data-nss-action="' + escapeAttr(action.value) + '"' : '';
            editor.insertHTML('<button type="button" class="nss-btn nss-btn--sm ' + variant.value + '" data-nss-widget="button"' + data + '>' +
                escapeHtml(text.value.trim() || '执行动作') + '</button>');
            editor.closePopover();
        });
        row.appendChild(insert);
    }

    function renderCheckbox(popover, editor) {
        const text = el('input', 'nss-input');
        text.value = '选项';
        const action = actionSelect();
        popover.appendChild(field('选项文字', text));
        popover.appendChild(field('勾选动作', action));
        const row = closeButton(popover, editor);
        const insert = el('button', 'nss-btn nss-btn--sm nss-btn--primary', '插入复选框');
        insert.type = 'button';
        insert.addEventListener('click', function () {
            const data = action.value ? ' data-nss-action="' + escapeAttr(action.value) + '"' : '';
            editor.insertHTML('<label class="nss-editor__checkbox" data-nss-widget="checkbox"><input type="checkbox"' + data + '> ' +
                escapeHtml(text.value.trim() || '选项') + '</label>');
            editor.closePopover();
        });
        row.appendChild(insert);
    }

    /* ---------------------------- Default toolbar ---------------------------- */

    function editorToolbar() {
        return [
            { type: 'button', icon: 'fa-rotate-left', title: '撤销', command: 'undo' },
            { type: 'button', icon: 'fa-rotate-right', title: '重做', command: 'redo' },
            { type: 'separator' },
            { type: 'toggle', icon: 'fa-heading', title: 'H2', isActive: function (editor) {
                const block = editor.currentBlock();
                return block && block.tagName === 'H2';
            }, onClick: function (editor) { editor.toggleBlock('h2'); } },
            { type: 'toggle', icon: 'fa-bold', title: '加粗', command: 'bold' },
            { type: 'toggle', icon: 'fa-italic', title: '斜体', command: 'italic' },
            { type: 'toggle', icon: 'fa-underline', title: '下划线', command: 'underline' },
            { type: 'toggle', icon: 'fa-strikethrough', title: '删除线', command: 'strikeThrough' },
            { type: 'toggle', icon: 'fa-quote-left', title: '引用', isActive: function (editor) {
                const block = editor.currentBlock();
                return block && block.tagName === 'BLOCKQUOTE';
            }, onClick: function (editor) { editor.exec('formatBlock', '<blockquote>'); } },
            { type: 'toggle', icon: 'fa-list-ul', title: '无序列表', command: 'insertUnorderedList' },
            { type: 'toggle', icon: 'fa-list-ol', title: '有序列表', command: 'insertOrderedList' },
            { type: 'separator' },
            { type: 'select', icon: 'fa-font', title: '字体', options: [
                { value: 'system-ui', label: '系统字体' },
                { value: 'Georgia, serif', label: '衬线' },
                { value: 'ui-monospace, monospace', label: '等宽' },
                { value: 'KaiTi, STKaiti, serif', label: '楷体' }
            ], onChange: function (editor, value) { editor.applyFontFamily(value); } },
            { type: 'select', icon: 'fa-text-height', title: '字号', options: [
                { value: '12', label: '12' }, { value: '14', label: '14' }, { value: '16', label: '16' },
                { value: '18', label: '18' }, { value: '24', label: '24' }, { value: '32', label: '32' }
            ], onChange: function (editor, value) { editor.applyFontSize(value); } },
            { type: 'popup', icon: 'fa-palette', title: '颜色', render: renderColor },
            { type: 'separator' },
            { type: 'toggle', icon: 'fa-align-left', title: '左对齐', command: 'justifyLeft' },
            { type: 'toggle', icon: 'fa-align-center', title: '居中', command: 'justifyCenter' },
            { type: 'toggle', icon: 'fa-align-right', title: '右对齐', command: 'justifyRight' },
            { type: 'separator' },
            { type: 'popup', icon: 'fa-link', title: '链接', render: renderLink },
            { type: 'popup', icon: 'fa-image', title: '图片', render: renderImage },
            { type: 'popup', icon: 'fa-music', title: '音频', render: renderAudio },
            { type: 'popup', icon: 'fa-table', title: '插入 CSV 表格', render: renderCsv },
            { type: 'popup', icon: 'fa-icons', title: '图标', render: renderIcon },
            { type: 'popup', icon: 'fa-keyboard', title: '特殊字符', render: renderUnicode },
            { type: 'popup', icon: 'fa-hand-pointer', title: '按钮', render: renderButton },
            { type: 'popup', icon: 'fa-square-check', title: '复选框', render: renderCheckbox }
        ];
    }

    /* ------------------------------- Actions ------------------------------- */

    Editor.actions = {
        toast: {
            label: 'Toast 提示',
            run: function () {
                if (nss.toast) {
                    nss.toast.success('来自编辑器内容的动作');
                }
            }
        },
        alert: {
            label: '弹出对话框',
            run: function () {
                if (nss.dialog) {
                    nss.dialog.alert({ title: '编辑器动作', content: '这段内容里的按钮/链接调用了预设的 JavaScript。' });
                }
            }
        },
        date: {
            label: '插入当前日期',
            run: function (editor) {
                editor.insertText(new Date().toLocaleDateString('zh-CN'));
            }
        }
    };

    Editor.registerAction = function (name, action) {
        Editor.actions[name] = action;
    };

    /* -------------------------------- Init -------------------------------- */

    function create(root, options) {
        return new Editor(root, options).init();
    }

    nss.editor = {
        create: create,
        Editor: Editor,
        ToolbarButton: ToolbarButton,
        ToggleButton: ToggleButton,
        SelectButton: SelectButton,
        PopupButton: PopupButton,
        actions: Editor.actions,
        registerAction: Editor.registerAction
    };

    function autoInit() {
        document.querySelectorAll('.nss-editor[data-nss-editor]').forEach(function (root) {
            if (root.__nssEditor) {
                return;
            }
            root.__nssEditor = create(root, {});
        });
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', autoInit);
    } else {
        autoInit();
    }
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/chart.js ----

/*!
 * nss-ui chart
 * 纯 SVG 图表：饼图、3D 饼图、环形图、柱状图、折线图、平滑折线、面积图、雷达图、散点图、K 线。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const NS = 'http://www.w3.org/2000/svg';

    function svg(tag, attrs, text) {
        const node = document.createElementNS(NS, tag);
        if (attrs) {
            Object.keys(attrs).forEach(function (key) {
                if (attrs[key] != null) {
                    node.setAttribute(key, attrs[key]);
                }
            });
        }
        if (text != null) {
            node.textContent = text;
        }
        return node;
    }

    function el(tag, className, text) {
        const node = document.createElement(tag);
        if (className) {
            node.className = className;
        }
        if (text != null) {
            node.textContent = text;
        }
        return node;
    }

    function color(index) {
        return 'var(--nss-chart-palette-' + ((index % 9) + 1) + ')';
    }

    function fill(node, clr) {
        node.style.fill = clr;
        return node;
    }

    function stroke(node, clr) {
        node.style.stroke = clr;
        return node;
    }

    function format(value) {
        const number = Number(value);
        if (!isFinite(number)) {
            return String(value);
        }
        if (Math.abs(number) >= 1000000) {
            return (number / 1000000).toFixed(1).replace(/\.0$/, '') + 'm';
        }
        if (Math.abs(number) >= 1000) {
            return (number / 1000).toFixed(1).replace(/\.0$/, '') + 'k';
        }
        return String(Math.round(number * 100) / 100);
    }

    function niceNumber(value, round) {
        const exp = Math.floor(Math.log10(value));
        const fraction = value / Math.pow(10, exp);
        let nice;
        if (round) {
            nice = fraction < 1.5 ? 1 : fraction < 3 ? 2 : fraction < 7 ? 5 : 10;
        } else {
            nice = fraction <= 1 ? 1 : fraction <= 2 ? 2 : fraction <= 5 ? 5 : 10;
        }
        return nice * Math.pow(10, exp);
    }

    function scaleFor(min, max, tickCount) {
        if (min === max) {
            min = Math.min(0, min);
            max = max === 0 ? 1 : max;
        }
        const range = niceNumber(max - min, false);
        const step = niceNumber(range / Math.max(1, tickCount - 1), true);
        const niceMin = Math.floor(min / step) * step;
        const niceMax = Math.ceil(max / step) * step;
        const ticks = [];
        for (let value = niceMin; value <= niceMax + step * 0.001; value += step) {
            ticks.push(Math.round(value * 1000) / 1000);
        }
        return { min: niceMin, max: niceMax, ticks: ticks };
    }

    function createSvg(width, height) {
        return svg('svg', {
            viewBox: '0 0 ' + width + ' ' + height,
            role: 'img',
            'aria-hidden': 'false',
            preserveAspectRatio: 'xMidYMid meet'
        });
    }

    function addTitle(node, text) {
        if (text == null || text === '') {
            return node;
        }
        node.appendChild(svg('title', null, text));
        return node;
    }

    function text(x, y, value, attrs) {
        return svg('text', Object.assign({
            x: x,
            y: y,
            'font-size': '10',
            fill: 'currentColor',
            'font-family': 'inherit'
        }, attrs || {}), value);
    }

    function line(x1, y1, x2, y2, attrs) {
        return svg('line', Object.assign({ x1: x1, y1: y1, x2: x2, y2: y2 }, attrs || {}));
    }

    function grid(svgNode, plot, scale) {
        scale.ticks.forEach(function (tick) {
            const y = plot.y(tick);
            svgNode.appendChild(line(plot.left, y, plot.left + plot.width, y, {
                stroke: 'var(--nss-color-border)',
                'stroke-width': '1',
                'stroke-dasharray': tick === 0 ? null : '2 4'
            }));
            svgNode.appendChild(text(plot.left - 8, y + 3, format(tick), {
                'text-anchor': 'end',
                fill: 'var(--nss-color-text-faint)'
            }));
        });
    }

    function axes(svgNode, plot, categories, scale, chartType) {
        grid(svgNode, plot, scale);
        svgNode.appendChild(line(plot.left, plot.top, plot.left, plot.top + plot.height, {
            stroke: 'var(--nss-color-border-strong)'
        }));
        svgNode.appendChild(line(plot.left, plot.top + plot.height, plot.left + plot.width, plot.top + plot.height, {
            stroke: 'var(--nss-color-border-strong)'
        }));
        categories.forEach(function (label, index) {
            const groupType = chartType === 'line' || chartType === 'smooth' || chartType === 'area';
            const x = groupType
                ? plot.left + (categories.length === 1 ? plot.width / 2 : plot.width / Math.max(1, categories.length - 1) * index)
                : plot.left + (plot.width / Math.max(1, categories.length)) * (index + 0.5);
            svgNode.appendChild(text(x, plot.top + plot.height + 18, label, {
                'text-anchor': 'middle',
                fill: 'var(--nss-color-text-muted)'
            }));
        });
    }

    function plotBox(width, height) {
        const left = 44;
        const right = 20;
        const top = 16;
        const bottom = 36;
        return {
            left: left,
            top: top,
            width: width - left - right,
            height: height - top - bottom,
            y: function (value, min, max) {
                return top + (height - top - bottom) * (1 - (value - min) / Math.max(0.0001, max - min));
            }
        };
    }

    function pointsFor(categories, series, plot, scale) {
        const step = plot.width / Math.max(1, categories.length - 1);
        return series.map(function (item) {
            return item.data.map(function (value, index) {
                return {
                    x: categories.length === 1 ? plot.left + plot.width / 2 : plot.left + step * index,
                    y: plot.y(value, scale.min, scale.max),
                    value: value,
                    label: categories[index]
                };
            });
        });
    }

    function straightPath(points) {
        return points.map(function (point, index) {
            return (index === 0 ? 'M' : 'L') + point.x.toFixed(2) + ' ' + point.y.toFixed(2);
        }).join(' ');
    }

    function smoothPath(points) {
        if (points.length < 3) {
            return straightPath(points);
        }
        let path = 'M' + points[0].x.toFixed(2) + ' ' + points[0].y.toFixed(2);
        for (let index = 0; index < points.length - 1; index += 1) {
            const p0 = points[Math.max(0, index - 1)];
            const p1 = points[index];
            const p2 = points[index + 1];
            const p3 = points[Math.min(points.length - 1, index + 2)];
            const cp1x = p1.x + (p2.x - p0.x) / 6;
            const cp1y = p1.y + (p2.y - p0.y) / 6;
            const cp2x = p2.x - (p3.x - p1.x) / 6;
            const cp2y = p2.y - (p3.y - p1.y) / 6;
            path += ' C' + cp1x.toFixed(2) + ' ' + cp1y.toFixed(2) + ',' +
                cp2x.toFixed(2) + ' ' + cp2y.toFixed(2) + ',' +
                p2.x.toFixed(2) + ' ' + p2.y.toFixed(2);
        }
        return path;
    }

    function drawCartesian(svgNode, type, data, options) {
        const width = options.width || 620;
        const height = options.height || 260;
        const categories = data.categories || [];
        const series = data.series || [];
        if (!series.length) {
            return false;
        }
        const values = [];
        series.forEach(function (item) {
            (item.data || []).forEach(function (value) {
                values.push(Number(value) || 0);
            });
        });
        const min = type === 'area' ? Math.min(0, Math.min.apply(null, values)) : Math.min(0, Math.min.apply(null, values));
        const max = Math.max(1, Math.max.apply(null, values));
        const scale = scaleFor(min, max, 5);
        const plot = plotBox(width, height);
        plot.y = function (value) {
            return plotBox(width, height).y(value, scale.min, scale.max);
        };
        axes(svgNode, plot, categories, scale, type);
        const baseline = plot.y(0);
        if (type === 'bar') {
            const group = plot.width / Math.max(1, categories.length);
            const bar = Math.max(3, Math.min(30, (group * 0.7) / Math.max(1, series.length)));
            categories.forEach(function (label, index) {
                const start = plot.left + group * index + (group - bar * series.length) / 2;
                series.forEach(function (item, seriesIndex) {
                    const value = Number(item.data[index]) || 0;
                    const y = plot.y(value);
                    const rect = svg('rect', {
                        x: start + seriesIndex * bar,
                        y: Math.min(y, baseline),
                        width: Math.max(2, bar - 2),
                        height: Math.max(1, Math.abs(baseline - y)),
                        rx: 2
                    });
                    rect.style.fill = item.color || color(seriesIndex);
                    addTitle(rect, label + ' · ' + item.name + '：' + format(value));
                    svgNode.appendChild(rect);
                });
            });
            return true;
        }
        const points = pointsFor(categories, series, plot, scale);
        series.forEach(function (item, index) {
            const pathData = type === 'smooth' ? smoothPath(points[index]) : straightPath(points[index]);
            if (type === 'area') {
                const area = svg('path', {
                    d: pathData + ' L' + points[index][points[index].length - 1].x.toFixed(2) + ' ' + baseline.toFixed(2) +
                        ' L' + points[index][0].x.toFixed(2) + ' ' + baseline.toFixed(2) + ' Z'
                });
                area.style.fill = item.color || color(index);
                area.style.opacity = '0.16';
                area.style.stroke = 'none';
                svgNode.appendChild(area);
            }
            const path = svg('path', {
                d: pathData,
                fill: 'none',
                'stroke-width': '2',
                'stroke-linecap': 'round',
                'stroke-linejoin': 'round'
            });
            path.style.stroke = item.color || color(index);
            svgNode.appendChild(path);
            points[index].forEach(function (point) {
                const circle = svg('circle', {
                    cx: point.x,
                    cy: point.y,
                    r: type === 'area' ? 2.5 : 3
                });
                circle.style.fill = item.color || color(index);
                circle.style.stroke = 'var(--nss-color-bg)';
                circle.style.strokeWidth = '1.5';
                addTitle(circle, point.label + ' · ' + item.name + '：' + format(point.value));
                svgNode.appendChild(circle);
            });
        });
        return true;
    }

    function drawCandlestick(svgNode, data, plot, width, height, options) {
        const items = data.data || [];
        if (!items.length) {
            return false;
        }
        const lows = items.map(function (item) { return item.low; });
        const highs = items.map(function (item) { return item.high; });
        const scale = scaleFor(Math.min.apply(null, lows), Math.max.apply(null, highs), 5);
        const y = function (value) { return plotBox(width, height).y(value, scale.min, scale.max); };
        axes(svgNode, plot, items.map(function (item) { return item.label; }), scale, 'bar');
        const step = plot.width / Math.max(1, items.length);
        const body = Math.max(3, Math.min(18, step * 0.5));
        items.forEach(function (item, index) {
            const x = plot.left + step * (index + 0.5);
            const up = item.close >= item.open;
            const colorValue = up ? 'var(--nss-chart-candle-up)' : 'var(--nss-chart-candle-down)';
            const wick = line(x, y(item.high), x, y(item.low), {
                stroke: colorValue,
                'stroke-width': '1'
            });
            svgNode.appendChild(wick);
            const top = Math.min(y(item.open), y(item.close));
            const rect = svg('rect', {
                x: x - body / 2,
                y: top,
                width: body,
                height: Math.max(1, Math.abs(y(item.open) - y(item.close))),
                rx: 1
            });
            rect.style.fill = colorValue;
            addTitle(rect, item.label + ' O:' + format(item.open) + ' H:' + format(item.high) +
                ' L:' + format(item.low) + ' C:' + format(item.close));
            svgNode.appendChild(rect);
        });
        return true;
    }

    function arcPath(cx, cy, radius, start, end) {
        const x1 = cx + radius * Math.cos(start);
        const y1 = cy + radius * Math.sin(start);
        const x2 = cx + radius * Math.cos(end);
        const y2 = cy + radius * Math.sin(end);
        const large = end - start > Math.PI ? 1 : 0;
        return 'M' + cx + ' ' + cy + ' L' + x1.toFixed(2) + ' ' + y1.toFixed(2) +
            ' A' + radius + ' ' + radius + ' 0 ' + large + ' 1 ' + x2.toFixed(2) + ' ' + y2.toFixed(2) + ' Z';
    }

    function doughnutPath(cx, cy, outer, inner, start, end) {
        const x1 = cx + outer * Math.cos(start);
        const y1 = cy + outer * Math.sin(start);
        const x2 = cx + outer * Math.cos(end);
        const y2 = cy + outer * Math.sin(end);
        const x3 = cx + inner * Math.cos(end);
        const y3 = cy + inner * Math.sin(end);
        const x4 = cx + inner * Math.cos(start);
        const y4 = cy + inner * Math.sin(start);
        const large = end - start > Math.PI ? 1 : 0;
        return 'M' + x1.toFixed(2) + ' ' + y1.toFixed(2) +
            ' A' + outer + ' ' + outer + ' 0 ' + large + ' 1 ' + x2.toFixed(2) + ' ' + y2.toFixed(2) +
            ' L' + x3.toFixed(2) + ' ' + y3.toFixed(2) +
            ' A' + inner + ' ' + inner + ' 0 ' + large + ' 0 ' + x4.toFixed(2) + ' ' + y4.toFixed(2) + ' Z';
    }

    function drawPie(svgNode, type, data, options) {
        const width = options.width || 620;
        const height = options.height || 260;
        const items = (data || []).map(function (item, index) {
            return {
                label: item.label,
                value: Number(item.value) || 0,
                color: item.color || color(index)
            };
        }).filter(function (item) { return item.value > 0; });
        const total = items.reduce(function (sum, item) { return sum + item.value; }, 0);
        if (!total) {
            return false;
        }
        const cx = width / 2;
        const cy = height / 2;
        const radius = Math.min(width, height) * 0.44;
        const inner = type === 'donut' ? radius * 0.58 : 0;
        let angle = -Math.PI / 2;
        items.forEach(function (item) {
            const slice = item.value / total * Math.PI * 2;
            if (type === 'pie3d') {
                const depth = 12;
                const bottom = svg('path', { d: inner ? doughnutPath(cx, cy + depth, radius, inner, angle, angle + slice) : arcPath(cx, cy + depth, radius, angle, angle + slice) });
                bottom.style.fill = item.color;
                bottom.style.opacity = '0.45';
                svgNode.appendChild(bottom);
            }
            const path = svg('path', {
                d: inner ? doughnutPath(cx, cy, radius, inner, angle, angle + slice) : arcPath(cx, cy, radius, angle, angle + slice)
            });
            path.style.fill = item.color;
            path.style.stroke = 'var(--nss-color-bg)';
            path.style.strokeWidth = '2';
            addTitle(path, item.label + '：' + format(item.value) + '（' + Math.round(item.value / total * 100) + '%）');
            svgNode.appendChild(path);
            if (slice > 0.16) {
                const mid = angle + slice / 2;
                const labelRadius = inner ? (radius + inner) / 2 : radius * 0.62;
                svgNode.appendChild(text(cx + Math.cos(mid) * labelRadius, cy + Math.sin(mid) * labelRadius + 3,
                    Math.round(item.value / total * 100) + '%', {
                        'text-anchor': 'middle',
                        fill: '#fff',
                        'font-weight': '600',
                        'font-size': '10'
                    }));
            }
            angle += slice;
        });
        if (type === 'donut') {
            svgNode.appendChild(text(cx, cy - 4, '总计', {
                'text-anchor': 'middle',
                fill: 'var(--nss-color-text-faint)',
                'font-size': '10'
            }));
            svgNode.appendChild(text(cx, cy + 16, format(total), {
                'text-anchor': 'middle',
                fill: 'var(--nss-color-text)',
                'font-size': '16',
                'font-weight': '600'
            }));
        }
        return true;
    }

    function drawRadar(svgNode, data, options) {
        const width = options.width || 620;
        const height = options.height || 280;
        const indicators = data.indicators || [];
        const series = data.series || [];
        if (!indicators.length || !series.length) {
            return false;
        }
        const cx = width / 2;
        const cy = height / 2 + 4;
        const radius = Math.min(width, height) * 0.33;
        const count = indicators.length;
        const angleFor = function (index) { return -Math.PI / 2 + index * Math.PI * 2 / count; };
        [0.25, 0.5, 0.75, 1].forEach(function (level) {
            const points = indicators.map(function (indicator, index) {
                const angle = angleFor(index);
                return (cx + Math.cos(angle) * radius * level).toFixed(2) + ',' +
                    (cy + Math.sin(angle) * radius * level).toFixed(2);
            }).join(' ');
            svgNode.appendChild(svg('polygon', {
                points: points,
                fill: 'none',
                stroke: 'var(--nss-color-border)',
                'stroke-width': '1'
            }));
        });
        indicators.forEach(function (indicator, index) {
            const angle = angleFor(index);
            const x = cx + Math.cos(angle) * radius;
            const y = cy + Math.sin(angle) * radius;
            svgNode.appendChild(line(cx, cy, x, y, { stroke: 'var(--nss-color-border)' }));
            const labelRadius = radius + 18;
            svgNode.appendChild(text(cx + Math.cos(angle) * labelRadius, cy + Math.sin(angle) * labelRadius + 3,
                indicator.name, {
                    'text-anchor': Math.abs(Math.cos(angle)) < 0.2 ? 'middle' : (Math.cos(angle) > 0 ? 'start' : 'end'),
                    fill: 'var(--nss-color-text-muted)'
                }));
        });
        series.forEach(function (item, seriesIndex) {
            const points = item.data.map(function (value, index) {
                const max = indicators[index].max || 100;
                const level = Math.max(0, Math.min(1, Number(value) / max));
                const angle = angleFor(index);
                return (cx + Math.cos(angle) * radius * level).toFixed(2) + ',' +
                    (cy + Math.sin(angle) * radius * level).toFixed(2);
            });
            const polygon = svg('polygon', { points: points.join(' ') });
            polygon.style.fill = item.color || color(seriesIndex);
            polygon.style.fillOpacity = '0.16';
            polygon.style.stroke = item.color || color(seriesIndex);
            polygon.style.strokeWidth = '2';
            svgNode.appendChild(polygon);
            points.forEach(function (point, index) {
                const parts = point.split(',');
                const circle = svg('circle', {
                    cx: parts[0],
                    cy: parts[1],
                    r: 3
                });
                circle.style.fill = item.color || color(seriesIndex);
                addTitle(circle, item.name + ' · ' + indicators[index].name + '：' + format(item.data[index]));
                svgNode.appendChild(circle);
            });
        });
        return true;
    }

    function drawScatter(svgNode, data, options) {
        const width = options.width || 620;
        const height = options.height || 260;
        const series = data.series || [];
        if (!series.length) {
            return false;
        }
        const all = [];
        series.forEach(function (item) {
            (item.points || []).forEach(function (point) { all.push(point); });
        });
        if (!all.length) {
            return false;
        }
        const xScale = scaleFor(Math.min.apply(null, all.map(function (p) { return p.x; })), Math.max.apply(null, all.map(function (p) { return p.x; })), 5);
        const yScale = scaleFor(Math.min.apply(null, all.map(function (p) { return p.y; })), Math.max.apply(null, all.map(function (p) { return p.y; })), 5);
        const plot = plotBox(width, height);
        grid(svgNode, { left: plot.left, top: plot.top, width: plot.width, height: plot.height, x: 0, y: function (value) { return plotBox(width, height).y(value, yScale.min, yScale.max); } }, yScale);
        svgNode.appendChild(line(plot.left, plot.top, plot.left, plot.top + plot.height, { stroke: 'var(--nss-color-border-strong)' }));
        svgNode.appendChild(line(plot.left, plot.top + plot.height, plot.left + plot.width, plot.top + plot.height, { stroke: 'var(--nss-color-border-strong)' }));
        xScale.ticks.forEach(function (tick) {
            const x = plot.left + (tick - xScale.min) / Math.max(0.0001, xScale.max - xScale.min) * plot.width;
            svgNode.appendChild(line(x, plot.top + plot.height, x, plot.top + plot.height + 4, { stroke: 'var(--nss-color-border-strong)' }));
            svgNode.appendChild(text(x, plot.top + plot.height + 17, format(tick), {
                'text-anchor': 'middle',
                fill: 'var(--nss-color-text-muted)'
            }));
        });
        series.forEach(function (item, seriesIndex) {
            (item.points || []).forEach(function (point) {
                const x = plot.left + (point.x - xScale.min) / Math.max(0.0001, xScale.max - xScale.min) * plot.width;
                const y = plotBox(width, height).y(point.y, yScale.min, yScale.max);
                const circle = svg('circle', { cx: x, cy: y, r: 3.5 });
                circle.style.fill = item.color || color(seriesIndex);
                circle.style.opacity = '0.8';
                addTitle(circle, item.name + '：(' + format(point.x) + ', ' + format(point.y) + ')');
                svgNode.appendChild(circle);
            });
        });
        return true;
    }

    function Chart(target, options) {
        this.root = typeof target === 'string' ? document.querySelector(target) : target;
        if (!this.root) {
            throw new Error('图表容器不存在');
        }
        this.options = Object.assign({ type: 'bar', height: 260, showLegend: true }, options || {});
        this.body = this.root.querySelector('.nss-chart__body');
        if (!this.body) {
            this.body = el('div', 'nss-chart__body');
            this.root.appendChild(this.body);
        }
    }

    Chart.prototype.render = function () {
        const self = this;
        const options = this.options;
        const width = Math.max(280, this.body.clientWidth || 620);
        options.width = width;
        const height = options.height || 260;
        this.root.classList.remove('nss-chart--empty', 'nss-chart--loading');
        if (options.title) {
            const title = this.root.querySelector('.nss-chart__title');
            if (title) {
                title.textContent = options.title;
            }
        }
        this.body.textContent = '';
        const svgNode = createSvg(width, height);
        svgNode.setAttribute('aria-label', options.title || '图表');
        this.body.appendChild(svgNode);
        let rendered = false;
        if (options.type === 'pie' || options.type === 'pie3d' || options.type === 'donut') {
            rendered = drawPie(svgNode, options.type, options.data || [], options);
        } else if (options.type === 'radar') {
            rendered = drawRadar(svgNode, options.data || {}, options);
        } else if (options.type === 'scatter') {
            rendered = drawScatter(svgNode, options.data || {}, options);
        } else if (options.type === 'candlestick') {
            rendered = drawCandlestick(svgNode, options.data || {}, plotBox(width, height), width, height, options);
        } else {
            rendered = drawCartesian(svgNode, options.type, options.data || {}, options);
        }
        if (!rendered) {
            svgNode.remove();
            this.root.classList.add('nss-chart--empty');
            this.body.textContent = options.emptyText || '暂无数据';
        }
        this.renderLegend(rendered);
        return this;
    };

    Chart.prototype.renderLegend = function (rendered) {
        const options = this.options;
        let legend = this.root.querySelector('.nss-chart__legend');
        if (!options.showLegend || !rendered) {
            if (legend) {
                legend.remove();
            }
            return;
        }
        if (!legend) {
            legend = el('div', 'nss-chart__legend');
            this.root.appendChild(legend);
        }
        legend.textContent = '';
        let items = [];
        if (options.type === 'pie' || options.type === 'pie3d' || options.type === 'donut') {
            items = (options.data || []).map(function (item, index) {
                return { label: item.label, color: item.color || color(index) };
            });
        } else if (options.type === 'candlestick') {
            items = [
                { label: '上涨', color: 'var(--nss-chart-candle-up)' },
                { label: '下跌', color: 'var(--nss-chart-candle-down)' }
            ];
        } else {
            items = (options.data.series || []).map(function (item, index) {
                return { label: item.name, color: item.color || color(index) };
            });
        }
        items.forEach(function (item) {
            const entry = el('span', 'nss-chart__legend-item');
            const dot = el('span', 'nss-chart__dot');
            dot.style.background = item.color;
            entry.appendChild(dot);
            entry.appendChild(document.createTextNode(item.label));
            legend.appendChild(entry);
        });
    };

    Chart.prototype.update = function (options) {
        this.options = Object.assign({}, this.options, options || {});
        this.render();
        return this;
    };

    function create(target, options) {
        return new Chart(target, options).render();
    }

    nss.chart = {
        create: create,
        render: create,
        Chart: Chart
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/components/layout.js ----

/*!
 * nss-ui layout
 * 布局交互：小屏侧栏开关、桌面折叠、遮罩/ESC 关闭。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});
    const dom = nss.dom;
    const STORAGE_KEY = 'nss-ui-layout-collapsed';

    function readCollapsed() {
        try {
            return global.localStorage.getItem(STORAGE_KEY) === '1';
        } catch (error) {
            return false;
        }
    }

    function writeCollapsed(collapsed) {
        try {
            global.localStorage.setItem(STORAGE_KEY, collapsed ? '1' : '0');
        } catch (error) {
            /* 忽略存储不可用 */
        }
    }

    function targetLayout(element) {
        const selector = element.getAttribute('data-nss-layout-toggle');
        if (selector && selector !== '') {
            return dom.qs(selector);
        }
        return element.closest('.nss-layout');
    }

    function syncToggles(layout, open) {
        dom.qsa('[data-nss-layout-toggle]', layout).forEach(function (button) {
            button.setAttribute('aria-expanded', open ? 'true' : 'false');
        });
    }

    function open(layout) {
        if (!layout) {
            return;
        }
        layout.classList.add('is-sidebar-open');
        syncToggles(layout, true);
        nss.event.emit(layout, 'nss:layout-open');
    }

    function close(layout) {
        if (!layout) {
            return;
        }
        layout.classList.remove('is-sidebar-open');
        syncToggles(layout, false);
        nss.event.emit(layout, 'nss:layout-close');
    }

    function toggle(layout) {
        if (!layout) {
            return;
        }
        if (layout.classList.contains('is-sidebar-open')) {
            close(layout);
        } else {
            open(layout);
        }
    }

    function collapse(layout, force) {
        if (!layout) {
            return;
        }
        const collapsed = force === undefined
            ? !layout.classList.contains('nss-layout--collapsed')
            : force;
        layout.classList.toggle('nss-layout--collapsed', collapsed);
        nss.event.emit(layout, 'nss:layout-collapse', { collapsed: collapsed });
    }

    function init(root) {
        dom.qsa('[data-nss-layout-toggle]', root).forEach(function (button) {
            if (button.__nssLayoutBound) {
                return;
            }
            button.__nssLayoutBound = true;
            button.setAttribute('aria-expanded', 'false');
            dom.on(button, 'click', function (event) {
                event.preventDefault();
                toggle(targetLayout(button));
            });
        });

        dom.qsa('[data-nss-layout-backdrop]', root).forEach(function (backdrop) {
            if (backdrop.__nssLayoutBound) {
                return;
            }
            backdrop.__nssLayoutBound = true;
            dom.on(backdrop, 'click', function () {
                close(backdrop.closest('.nss-layout'));
            });
        });

        if (readCollapsed() && global.innerWidth > 960) {
            dom.qsa('.nss-layout', root).forEach(function (layout) {
                layout.classList.add('nss-layout--collapsed');
            });
        }

        dom.qsa('[data-nss-layout-collapse]', root).forEach(function (button) {
            if (button.__nssLayoutBound) {
                return;
            }
            button.__nssLayoutBound = true;
            dom.on(button, 'click', function (event) {
                event.preventDefault();
                collapse(button.closest('.nss-layout'));
            });
        });
    }

    dom.on(document, 'keydown', function (event) {
        if (event.key !== 'Escape') {
            return;
        }
        dom.qsa('.nss-layout.is-sidebar-open').forEach(function (layout) {
            close(layout);
        });
    });

    nss.layout = {
        init: init,
        open: open,
        close: close,
        toggle: toggle,
        collapse: collapse
    };
})(typeof window !== 'undefined' ? window : this);

// ---- src/js/core/init.js ----

/*!
 * nss-ui init
 * 唯一入口：版本、自动初始化、手动初始化。
 */
(function (global) {
    'use strict';

    const nss = global.nss || (global.nss = {});

    nss.version = '0.1.0';

    nss.ready = function (callback) {
        if (document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', callback, { once: true });
        } else {
            callback();
        }
        return nss;
    };

    nss.init = function (root) {
        root = root || document;
        if (nss.dialog && typeof nss.dialog.bind === 'function') {
            nss.dialog.bind(root);
        }
        if (nss.drawer && typeof nss.drawer.bind === 'function') {
            nss.drawer.bind(root);
        }
        if (nss.dropdown && typeof nss.dropdown.init === 'function') {
            nss.dropdown.init(root);
        }
        if (nss.tabs && typeof nss.tabs.init === 'function') {
            nss.tabs.init(root);
        }
        if (nss.layout && typeof nss.layout.init === 'function') {
            nss.layout.init(root);
        }
        return nss;
    };

    if (!document.documentElement.hasAttribute('data-nss-no-auto')) {
        nss.ready(function () {
            nss.init(document);
            document.documentElement.setAttribute('data-nss-ready', '1');
            if (nss.event && typeof nss.event.emit === 'function') {
                nss.event.emit(document, 'nss:ready');
            }
        });
    }
})(typeof window !== 'undefined' ? window : this);
