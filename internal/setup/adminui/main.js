// Juniper Tally setup page for the PocketBase dashboard.
// Settings -> Extensions -> Juniper Tally  (/_/#/settings/extensions/juniper-setup)
// Everything is saved through the superuser-only /api/lineledger/setup API.
// Extension assets are public: keep secrets out of this file.
(function () {
    const API = "/api/lineledger/setup";

    function field(id, label, input, hint) {
        return t.div(
            { className: "field" },
            t.label({ htmlFor: id }, label),
            input,
            hint ? t.div({ className: "help-block" }, hint) : null,
        );
    }

    function lockedHint(data, key) {
        return () => {
            const name = data.state?.locked?.[key];
            return name ? "Set by " + name + " in the server environment." : "";
        };
    }

    function isLocked(data, key) {
        return () => !!data.state?.locked?.[key];
    }

    function textInput(data, id, key, getter, setter, type = "text", extra = {}) {
        return t.input({
            id,
            name: id,
            type,
            value: () => getter() ?? "",
            disabled: isLocked(data, key),
            oninput: (e) => setter(type === "number" ? parseInt(e.target.value, 10) || 0 : e.target.value),
            ...extra,
        });
    }

    function render() {
        const data = store({
            state: null,
            form: null,
            signIn: null,
            admin: { name: "", email: "", password: "", confirm: "" },
            isLoading: true,
            isSaving: false,
            report: "",
            error: "",
        });

        function adopt(state) {
            data.state = state;
            data.form = JSON.parse(JSON.stringify(state.settings));
            data.form.smtp.password = "";
            data.form.superuserIpsText = (state.settings.superuserIps || []).join("\n");
            data.signIn = { passkeys: state.signIn.passkeys, oauth2Server: state.signIn.oauth2Server };
        }

        async function load() {
            data.isLoading = true;
            try {
                adopt(await app.pb.send(API, { method: "GET" }));
            } catch (err) {
                app.checkApiError(err);
            }
            data.isLoading = false;
        }

        async function saveSettings() {
            if (data.isSaving) return;
            data.isSaving = true;
            data.error = "";
            data.report = "";
            const body = JSON.parse(JSON.stringify(data.form));
            body.superuserIps = (body.superuserIpsText || "")
                .split(/[\s,]+/)
                .map((v) => v.trim())
                .filter(Boolean);
            delete body.superuserIpsText;
            delete body.smtp.hasPassword;
            try {
                const state = await app.pb.send(API, { method: "PUT", body });
                adopt(state);
                data.report = state.report || "";
                app.toasts.success("Saved the Juniper Tally settings.");
            } catch (err) {
                data.error = err?.response?.message || err?.message || "The settings were not saved.";
            }
            data.isSaving = false;
        }

        async function saveSignIn() {
            if (data.isSaving) return;
            data.isSaving = true;
            try {
                adopt(await app.pb.send(API + "/sign-in", { method: "PUT", body: data.signIn }));
                app.toasts.success("Saved the sign-in options.");
            } catch (err) {
                app.checkApiError(err);
            }
            data.isSaving = false;
        }

        async function createAdmin() {
            if (data.isSaving) return;
            if (data.admin.password !== data.admin.confirm) {
                app.toasts.error("The passwords do not match.");
                return;
            }
            data.isSaving = true;
            try {
                await app.pb.send(API + "/site-admin", {
                    method: "POST",
                    body: { name: data.admin.name, email: data.admin.email, password: data.admin.password },
                });
                data.admin = { name: "", email: "", password: "", confirm: "" };
                app.toasts.success("The site admin was created. They can now sign in to Juniper Tally.");
                await load();
            } catch (err) {
                app.toasts.error(err?.response?.message || "The site admin was not created.");
            }
            data.isSaving = false;
        }

        load();

        const f = () => data.form;

        const siteSection = () =>
            t.div(
                { className: "grid" },
                t.div({ className: "col-lg-12" }, t.h6(null, "Site")),
                t.div(
                    { className: "col-lg-6" },
                    field(
                        "jt.publicUrl",
                        "Public URL",
                        textInput(data, "jt.publicUrl", "publicUrl", () => f().publicUrl, (v) => (f().publicUrl = v), "url", { required: true }),
                        () => lockedHint(data, "publicUrl")() || "The address people use, with no path (https:// in production). Passkeys and sign-in links use it.",
                    ),
                ),
                t.div(
                    { className: "col-lg-6" },
                    field(
                        "jt.appName",
                        "Application name",
                        textInput(data, "jt.appName", "appName", () => f().appName, (v) => (f().appName = v), "text", { required: true }),
                        lockedHint(data, "appName"),
                    ),
                ),
            );

        const mailSection = () =>
            t.div(
                { className: "grid m-t-base" },
                t.div({ className: "col-lg-12" }, t.h6(null, "Mail"), t.p({ className: "txt-hint" }, "Staff sign-in emails a one-time code, so mail must work before anyone can sign in.")),
                t.div(
                    { className: "col-lg-6" },
                    field("jt.senderName", "Sender name", textInput(data, "jt.senderName", "senderName", () => f().senderName, (v) => (f().senderName = v)), lockedHint(data, "senderName")),
                ),
                t.div(
                    { className: "col-lg-6" },
                    field("jt.senderAddress", "Sender address", textInput(data, "jt.senderAddress", "senderAddress", () => f().senderAddress, (v) => (f().senderAddress = v), "email"), lockedHint(data, "senderAddress")),
                ),
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.input({
                            id: "jt.smtp.enabled",
                            type: "checkbox",
                            className: "switch",
                            checked: () => !!f().smtp.enabled,
                            disabled: isLocked(data, "smtp.enabled"),
                            onchange: (e) => (f().smtp.enabled = e.target.checked),
                        }),
                        t.label({ htmlFor: "jt.smtp.enabled" }, "Send mail through an SMTP server"),
                        t.div({ className: "help-block" }, lockedHint(data, "smtp.enabled")),
                    ),
                ),
                t.div(
                    { className: "col-lg-4" },
                    field("jt.smtp.host", "SMTP host", textInput(data, "jt.smtp.host", "smtp.host", () => f().smtp.host, (v) => (f().smtp.host = v)), lockedHint(data, "smtp.host")),
                ),
                t.div(
                    { className: "col-lg-2" },
                    field("jt.smtp.port", "Port", textInput(data, "jt.smtp.port", "smtp.port", () => f().smtp.port, (v) => (f().smtp.port = v), "number", { min: 1, max: 65535 }), lockedHint(data, "smtp.port")),
                ),
                t.div(
                    { className: "col-lg-3" },
                    field("jt.smtp.username", "Username", textInput(data, "jt.smtp.username", "smtp.username", () => f().smtp.username, (v) => (f().smtp.username = v), "text", { autocomplete: "off" }), lockedHint(data, "smtp.username")),
                ),
                t.div(
                    { className: "col-lg-3" },
                    field(
                        "jt.smtp.password",
                        "Password",
                        textInput(data, "jt.smtp.password", "smtp.password", () => f().smtp.password, (v) => (f().smtp.password = v), "password", {
                            autocomplete: "new-password",
                            placeholder: () => (data.state?.settings?.smtp?.hasPassword ? "Saved; leave blank to keep" : ""),
                        }),
                        lockedHint(data, "smtp.password"),
                    ),
                ),
                t.div(
                    { className: "col-lg-4" },
                    field(
                        "jt.smtp.tls",
                        "Encryption",
                        t.select(
                            {
                                id: "jt.smtp.tls",
                                disabled: isLocked(data, "smtp.tls"),
                                value: () => (f().smtp.tls ? "true" : "false"),
                                onchange: (e) => (f().smtp.tls = e.target.value === "true"),
                            },
                            t.option({ value: "false", selected: () => !f().smtp.tls }, "STARTTLS when offered (port 587)"),
                            t.option({ value: "true", selected: () => !!f().smtp.tls }, "Implicit TLS (port 465)"),
                        ),
                        lockedHint(data, "smtp.tls"),
                    ),
                ),
                t.div(
                    { className: "col-lg-4" },
                    field(
                        "jt.smtp.authMethod",
                        "Login method",
                        t.select(
                            {
                                id: "jt.smtp.authMethod",
                                disabled: isLocked(data, "smtp.authMethod"),
                                onchange: (e) => (f().smtp.authMethod = e.target.value),
                            },
                            t.option({ value: "PLAIN", selected: () => f().smtp.authMethod !== "LOGIN" }, "PLAIN"),
                            t.option({ value: "LOGIN", selected: () => f().smtp.authMethod === "LOGIN" }, "LOGIN"),
                        ),
                        lockedHint(data, "smtp.authMethod"),
                    ),
                ),
                t.div(
                    { className: "col-lg-4" },
                    field("jt.smtp.localName", "EHLO name (optional)", textInput(data, "jt.smtp.localName", "smtp.localName", () => f().smtp.localName, (v) => (f().smtp.localName = v)), lockedHint(data, "smtp.localName")),
                ),
                t.div(
                    { className: "col-lg-12" },
                    t.button(
                        {
                            type: "button",
                            className: "btn sm secondary",
                            onclick: () => app.modals.openMailTest && app.modals.openMailTest("users", "otp"),
                        },
                        t.span({ className: "txt" }, "Send a test sign-in code email"),
                    ),
                    t.span({ className: "txt-hint m-l-10" }, "Save first; the test uses the saved settings."),
                ),
            );

        const securitySection = () =>
            t.div(
                { className: "grid m-t-base" },
                t.div({ className: "col-lg-12" }, t.h6(null, "Dashboard and proxy")),
                t.div(
                    { className: "col-lg-6" },
                    field(
                        "jt.superuserIps",
                        "Superuser IP allowlist",
                        t.textarea({
                            id: "jt.superuserIps",
                            rows: 3,
                            disabled: isLocked(data, "superuser.ips"),
                            value: () => f().superuserIpsText || "",
                            oninput: (e) => (f().superuserIpsText = e.target.value),
                        }),
                        () => lockedHint(data, "superuser.ips")() || "One IP or CIDR per line. Empty allows any address. It must include the address you use now.",
                    ),
                ),
                t.div(
                    { className: "col-lg-6" },
                    field(
                        "jt.superuserMfa",
                        "Superuser two-factor (emailed code)",
                        t.select(
                            {
                                id: "jt.superuserMfa",
                                disabled: isLocked(data, "superuser.mfa"),
                                onchange: (e) => (f().superuserMfa = e.target.value),
                            },
                            t.option({ value: "auto", selected: () => f().superuserMfa === "auto" }, "Automatic (on in production)"),
                            t.option({ value: "enabled", selected: () => f().superuserMfa === "enabled" }, "On (needs working mail)"),
                            t.option({ value: "disabled", selected: () => f().superuserMfa === "disabled" }, "Off (local only)"),
                        ),
                        lockedHint(data, "superuser.mfa"),
                    ),
                    field(
                        "jt.logDays",
                        "Request log retention (days)",
                        textInput(data, "jt.logDays", "logs.maxDays", () => f().requestLogMaxDays, (v) => (f().requestLogMaxDays = v), "number", { min: 0, max: 3650 }),
                        lockedHint(data, "logs.maxDays"),
                    ),
                ),
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.input({
                            id: "jt.trustForwardedFor",
                            type: "checkbox",
                            className: "switch",
                            checked: () => !!f().trustForwardedFor,
                            disabled: isLocked(data, "trustForwardedFor"),
                            onchange: (e) => (f().trustForwardedFor = e.target.checked),
                        }),
                        t.label({ htmlFor: "jt.trustForwardedFor" }, "Trust X-Forwarded-For (only behind a proxy that replaces it)"),
                        t.div({ className: "help-block" }, lockedHint(data, "trustForwardedFor")),
                    ),
                ),
            );

        const settingsForm = () =>
            t.form(
                {
                    className: "block",
                    inert: () => data.isSaving,
                    onsubmit: (e) => {
                        e.preventDefault();
                        saveSettings();
                    },
                },
                t.div(
                    { className: "alert info m-b-base" },
                    t.div(
                        { className: "content" },
                        t.p(null, () => "Environment: " + (data.state?.environment || "local") + ". "),
                        t.p(null, "Values set by LINELEDGER_* environment variables are applied when the server starts and cannot be changed here."),
                    ),
                ),
                siteSection(),
                mailSection(),
                securitySection(),
                () => (data.error ? t.div({ className: "alert danger m-t-base" }, t.div({ className: "content" }, data.error)) : null),
                () => (data.report ? t.pre({ className: "m-t-base txt-sm" }, data.report) : null),
                t.div(
                    { className: "flex m-t-base" },
                    t.button({ type: "submit", className: "btn expanded-lg", disabled: () => data.isSaving }, t.span({ className: "txt" }, "Save settings")),
                ),
            );

        const signInForm = () =>
            t.form(
                {
                    className: "block m-t-lg",
                    inert: () => data.isSaving,
                    onsubmit: (e) => {
                        e.preventDefault();
                        saveSignIn();
                    },
                },
                t.h6(null, "Staff sign-in"),
                t.div(
                    { className: "field m-t-sm" },
                    t.input({
                        id: "jt.passkeys",
                        type: "checkbox",
                        className: "switch",
                        checked: () => !!data.signIn?.passkeys,
                        onchange: (e) => (data.signIn.passkeys = e.target.checked),
                    }),
                    t.label({ htmlFor: "jt.passkeys" }, "Passkeys"),
                    t.div({ className: "help-block" }, "Staff can add a passkey after signing in and then sign in with it alone. A password sign-in still needs the emailed code."),
                ),
                t.div(
                    { className: "field m-t-sm" },
                    t.input({
                        id: "jt.oauth2Server",
                        type: "checkbox",
                        className: "switch",
                        checked: () => !!data.signIn?.oauth2Server,
                        onchange: (e) => (data.signIn.oauth2Server = e.target.checked),
                    }),
                    t.label({ htmlFor: "jt.oauth2Server" }, "Sign in with Juniper Tally (OAuth2 / OpenID Connect server)"),
                    t.div(
                        { className: "help-block" },
                        () => "Lets other apps you trust sign staff in. Issuer: " + (data.state?.signIn?.issuer || "") + ". ",
                        () => (data.state?.signIn?.oauth2Clients || 0) + " app(s) registered. Add apps under Collections → users → Options → OAuth2 server. ",
                        "AI and MCP clients keep using the separate scoped MCP sign-in.",
                    ),
                ),
                t.div(
                    { className: "flex m-t-base" },
                    t.button({ type: "submit", className: "btn secondary", disabled: () => data.isSaving }, t.span({ className: "txt" }, "Save sign-in options")),
                ),
            );

        const adminForm = () => {
            if (data.state?.siteAdmin?.exists) {
                return t.div(
                    { className: "block m-t-lg" },
                    t.h6(null, "Site admin"),
                    t.p({ className: "txt-hint" }, "A site admin exists. Add more people from the site admin console inside Juniper Tally."),
                );
            }
            return t.form(
                {
                    className: "block m-t-lg",
                    inert: () => data.isSaving,
                    onsubmit: (e) => {
                        e.preventDefault();
                        createAdmin();
                    },
                },
                t.h6(null, "Create the first site admin"),
                t.p({ className: "txt-hint" }, "This person manages Juniper Tally itself: companies, users, and support. Set up mail first: their first sign-in needs the emailed code."),
                t.div(
                    { className: "grid m-t-sm" },
                    t.div({ className: "col-lg-6" }, field("jt.admin.name", "Name", t.input({ id: "jt.admin.name", type: "text", required: true, value: () => data.admin.name, oninput: (e) => (data.admin.name = e.target.value) }))),
                    t.div({ className: "col-lg-6" }, field("jt.admin.email", "Email", t.input({ id: "jt.admin.email", type: "email", required: true, value: () => data.admin.email, oninput: (e) => (data.admin.email = e.target.value) }))),
                    t.div({ className: "col-lg-6" }, field("jt.admin.password", "Password", t.input({ id: "jt.admin.password", type: "password", autocomplete: "new-password", required: true, value: () => data.admin.password, oninput: (e) => (data.admin.password = e.target.value) }))),
                    t.div({ className: "col-lg-6" }, field("jt.admin.confirm", "Confirm password", t.input({ id: "jt.admin.confirm", type: "password", autocomplete: "new-password", required: true, value: () => data.admin.confirm, oninput: (e) => (data.admin.confirm = e.target.value) }))),
                ),
                t.div(
                    { className: "flex m-t-base" },
                    t.button({ type: "submit", className: "btn", disabled: () => data.isSaving }, t.span({ className: "txt" }, "Create site admin")),
                ),
            );
        };

        return t.div(
            { className: "juniper-setup" },
            () => {
                if (data.isLoading || !data.form) {
                    return t.div({ className: "block txt-center" }, t.span({ className: "loader lg" }));
                }
                return t.div(null, settingsForm(), signInForm(), adminForm());
            },
        );
    }

    app.routes.settingsPage(
        { id: "juniper-setup", label: "Juniper Tally", icon: "ri-book-2-line", inExtensions: true },
        render,
    );
})();
