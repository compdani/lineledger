#!/usr/bin/env python3
"""Build web/src/docs/content.ts from the Laravel documentation Blade pages.

The Laravel docs are Livewire components: a small PHP header followed by a
Blade body. This script extracts the body's ordered blocks (headings, text,
lists, Flux tables, plain tables, screenshots and callouts) so the Vue docs
render tables and figures instead of flattening everything into paragraphs.

Run from the repository root:
    python3 migration/build_docs.py
"""

from __future__ import annotations

import html
import json
import re
import sys
from pathlib import Path

# Resolve against the repository root rather than the caller's working
# directory. Running this from another directory used to find no pages and
# overwrite content.ts with an empty list.
ROOT = Path(__file__).resolve().parent.parent
SOURCE = ROOT / "old/resources/views/pages/docs"
TARGET = ROOT / "web/src/docs/content.ts"


def unescape_php(text: str) -> str:
    return (
        text.replace("\\'", "'")
        .replace('\\"', '"')
        .replace("\\\\", "\\")
        .replace("\\n", "\n")
        .replace("\\t", "\t")
    )


TRANS_RE = re.compile(
    r"\{\{\s*__\(\s*(['\"])((?:\\.|(?!\1).)*)\1.*?\}\}", re.S
)
BARE_TRANS_RE = re.compile(r"__\(\s*(['\"])((?:\\.|(?!\1).)*)\1[^)]*\)", re.S)


def translate(text: str) -> str:
    def replace(match: re.Match[str]) -> str:
        return unescape_php(match.group(2))

    text = TRANS_RE.sub(replace, text)
    text = BARE_TRANS_RE.sub(replace, text)
    # Blade comments and unresolved expressions.
    text = re.sub(r"\{\{--.*?--\}\}", " ", text, flags=re.S)
    text = re.sub(r"\{\{.*?\}\}", " ", text, flags=re.S)
    text = re.sub(r"\{!!.*?!!\}", " ", text, flags=re.S)
    # Blade control directives (their branch content stays in the body).
    text = re.sub(r"@(if|elseif|else|endif|foreach|endforeach|php|endphp|empty|endempty|unless|endunless|auth|endauth|guest|endguest)\b[^\n]*", " ", text)
    # Tags become spaces so adjacent words do not join.
    text = re.sub(r"<br\s*/?>", " ", text, flags=re.I)
    text = re.sub(r"</(p|div|li|h[1-6]|tr|td|th|table|ul|ol)>", " ", text, flags=re.I)
    text = re.sub(r"<[^>]+>", " ", text)
    text = html.unescape(text)
    text = re.sub(r"[ \t\r\f\v]+", " ", text)
    text = re.sub(r"\n\s*\n+", "\n", text)
    return text.strip()


def attribute(attrs: str, name: str) -> str:
    match = re.search(rf"(?::)?{re.escape(name)}=\"([^\"]*)\"", attrs, re.S)
    return translate(match.group(1)) if match else ""


def extract_title(raw: str) -> str:
    match = re.search(r"#\[Title\('Documentation\s*—\s*(.*?)'\)\]", raw)
    if match:
        return unescape_php(match.group(1))
    match = re.search(r"#\[Title\('(.*?)'\)\]", raw)
    return unescape_php(match.group(1)) if match else ""


def figure_block(attrs: str) -> dict[str, str]:
    src = attribute(attrs, "src")
    asset = re.search(r"asset\(\s*'([^']+)'\s*\)", attrs)
    if asset:
        src = "/" + asset.group(1).lstrip("/")
    return {
        "type": "figure",
        "src": src,
        "alt": attribute(attrs, "alt"),
        "caption": attribute(attrs, "caption"),
    }


BLOCK_RE = re.compile(
    r"<x-docs\.figure\b[^>]*/>"
    r"|<x-docs\.callout\b(?P<callout_attrs>[^>]*)>(?P<callout_body>.*?)</x-docs\.callout>"
    r"|<flux:heading\b[^>]*>(?P<heading>.*?)</flux:heading>"
    r"|<flux:subheading\b[^>]*>(?P<subheading>.*?)</flux:subheading>"
    r"|<flux:text\b[^>]*>(?P<text>.*?)</flux:text>"
    r"|<flux:table\b[^>]*>(?P<flux_table>.*?)</flux:table>"
    r"|<table\b[^>]*>(?P<table>.*?)</table>"
    r"|<(?P<list_tag>ul|ol)\b[^>]*>(?P<list>.*?)</(?P=list_tag)>"
    r"|<pre\b[^>]*>(?P<pre>.*?)</pre>"
    r"|<p\b[^>]*>(?P<para>.*?)</p>",
    re.S,
)


def extract_list(body: str) -> list[str]:
    items = re.findall(r"<li\b[^>]*>(.*?)</li>", body, re.S)
    return [translate(item) for item in items if translate(item)]


def extract_flux_table(body: str) -> dict[str, object]:
    columns = [
        translate(item)
        for item in re.findall(r"<flux:table\.column\b[^>]*>(.*?)</flux:table\.column>", body, re.S)
    ]
    rows: list[list[str]] = []
    for row in re.findall(r"<flux:table\.row\b[^>]*>(.*?)</flux:table\.row>", body, re.S):
        cells = re.findall(r"<flux:table\.cell\b[^>]*>(.*?)</flux:table\.cell>", row, re.S)
        if cells:
            rows.append([translate(cell) for cell in cells])
    return {"type": "table", "columns": columns, "rows": rows}


def extract_plain_table(body: str) -> dict[str, object]:
    columns = [translate(cell) for cell in re.findall(r"<th\b[^>]*>(.*?)</th>", body, re.S)]
    rows: list[list[str]] = []
    for row in re.findall(r"<tr\b[^>]*>(.*?)</tr>", body, re.S):
        cells = re.findall(r"<td\b[^>]*>(.*?)</td>", row, re.S)
        if cells:
            rows.append([translate(cell) for cell in cells])
    return {"type": "table", "columns": columns, "rows": rows}


def extract_blocks(raw: str) -> list[dict[str, object]]:
    body = raw.split("?>", 1)[1] if "?>" in raw else raw
    body = re.sub(r"\{\{--.*?--\}\}", " ", body, flags=re.S)
    blocks: list[dict[str, object]] = []
    consumed_until = -1
    matches = list(BLOCK_RE.finditer(body))
    for match in matches:
        if match.start() < consumed_until:
            continue
        if match.group(0).startswith("<x-docs.figure"):
            consumed_until = match.end()
            blocks.append(figure_block(match.group(0)))
            continue
        if match.group("callout_body") is not None:
            consumed_until = match.end()
            attrs = match.group("callout_attrs") or ""
            kind = attribute(attrs, "type") or "note"
            heading = attribute(attrs, "heading")
            text = translate(match.group("callout_body"))
            blocks.append(
                {
                    "type": "callout",
                    "kind": kind,
                    "heading": heading or {"tip": "Tip", "warning": "Heads up"}.get(kind, "Note"),
                    "text": text,
                }
            )
            continue
        if match.group("heading") is not None:
            consumed_until = match.end()
            blocks.append({"type": "heading", "text": translate(match.group("heading"))})
            continue
        if match.group("subheading") is not None:
            consumed_until = match.end()
            blocks.append({"type": "subheading", "text": translate(match.group("subheading"))})
            continue
        if match.group("text") is not None:
            consumed_until = match.end()
            text = translate(match.group("text"))
            if text:
                blocks.append({"type": "paragraph", "text": text})
            continue
        if match.group("flux_table") is not None:
            consumed_until = match.end()
            blocks.append(extract_flux_table(match.group("flux_table")))
            continue
        if match.group("table") is not None:
            consumed_until = match.end()
            blocks.append(extract_plain_table(match.group("table")))
            continue
        if match.group("list") is not None:
            consumed_until = match.end()
            items = extract_list(match.group("list"))
            if items:
                blocks.append(
                    {
                        "type": "list",
                        "ordered": match.group("list_tag") == "ol",
                        "items": items,
                    }
                )
            continue
        if match.group("pre") is not None:
            consumed_until = match.end()
            text = translate(match.group("pre"))
            if text:
                blocks.append({"type": "code", "text": text})
            continue
        if match.group("para") is not None:
            consumed_until = match.end()
            text = translate(match.group("para"))
            if text:
                blocks.append({"type": "paragraph", "text": text})
    return blocks


RETIRED_PAGES = {"languages", "united-kingdom"}
OUT_OF_SCOPE_COPY = re.compile(
    r"\b(?:CPP2?|QPP2?|QPIP|TD1|T4A?|RL-?1|ROE|PD7A|GIFI|CRA|SINs?|T3010|T2125|T5013|CCA|"
    r"Revenu Qu[eé]bec|Qu[eé]bec|UK|United Kingdom|French|Français|Canada Revenue Agency)\b"
    r"|capital cost allowance|document language|interface language|APP_LOCALE|official donation receipts?",
    re.I,
)

# These Laravel pages describe workflows that changed materially in PocketBase.
POCKETBASE_GUIDES = {
    "payroll": [
        ("Set up an employee", "Open Payroll → Employee setup to enter the employee’s pay frequency, rate, vacation policy and recurring items. An employee tax ID is encrypted when saved."),
        ("Calculate and post", "Create a pay run, select employees, enter their hours or regular pay, and review the draft. Net pay is gross pay less explicit deductions. Automatic US withholding is planned after parity."),
        ("Pay and reverse", "Post the pay run to record wages, contributions, deductions and net pay clearing. Payroll checks pay down clearing. Void issued checks before voiding the run."),
    ],
    "tax-returns": [
        ("Prepare a return", "Open Sales tax returns, set up a sales tax agency and its payable account, and define the rates you need. Select an agency and period to review the prepared amounts."),
        ("File or void", "Review the return before marking it filed. Filing locks the agency’s period against changes. Void a filing to reverse it and reopen the period."),
    ],
    "creating-a-company": [
        ("Start the wizard", "After signing in and accepting the legal documents, open /welcome for a first company or choose New company at /companies/new. Juniper Tally starts with US company settings and USD home currency."),
        ("Set the company defaults", "Enter the company name, state, time zone and fiscal year. Choose the organization type and industry, review enabled modules, select the chart and set sales-tax preferences. Modules can be changed later in Company settings."),
        ("Choose how to start the books", "Start fresh or select Import from QuickBooks and choose Opening balances or Full transaction history. With Start fresh, use the Opening balances workspace if you already have closing figures to enter."),
        ("Continue setup", "The creator is the owner. Use Company settings to manage the company, invite staff and review branding. A dashboard banner lets authorized staff resume an unfinished QuickBooks import."),
    ],
    "employee-portal": [
        ("Sign in", "Open the employee portal for your company. Use the emailed code or the company-scoped password if it was enabled for your contact. Portal access is separate from the staff workspace."),
        ("View pay statements", "Pay History shows your posted pay statements with period, gross pay, deductions and net pay."),
        ("Time and time off", "Use the portal time and time-off pages to review or submit records when those workflows are enabled for the company."),
    ],
    "self-hosting": [
        ("Run Juniper Tally on PocketBase", "The candidate uses one Go service for the Vue workspace, native APIs, scheduler and durable workers. The production image embeds the Vue build. Run one writable instance on one persistent PocketBase volume."),
        ("Start with a fresh volume", "Apply migrate up and ops bootstrap, then configure SMTP and provision the first staff site administrator with admin:provision. Keep the native operator Dashboard behind the operator network. Staff sign in with a password and an emailed code."),
        ("Back up the instance and the company", "Keep native PocketBase backups off-host together with the matching image and secret references. Company owners can create a signed ZIP in Settings → Backup & Export and download it within seven days. Restoring a tenant bundle creates a separate company. It is distinct from restoring a whole instance."),
        ("Rehearse an upgrade", "Restore the backup to an isolated copy with the original encryption keys. Run lineledger app:upgrade --dry-run and then lineledger app:upgrade --verify against the restored data. Confirm readiness, sign-in, protected downloads and ledger integrity before promoting the image."),
        ("Recover an installation", "Stop writes and restore the matching pre-upgrade backup, files, keys and image when a release must be rolled back. The initial schema baseline refuses migrate down."),
        ("Deployment instructions", "In the Juniper Tally source, see deploy/pocketbase/README.md for the Compose example, production environment, direct HTTPS and optional reverse proxy. See docs/operator-runbooks.md for setup, backup and recovery procedures."),
    ],
    "api": [
        ("REST API", "Use /api/v1/openapi.json on your instance for the available endpoints and request shapes. Requests use one company-scoped API key. The key determines the company; the company slug is absent from v1 resource URLs."),
        ("Issue or revoke a key", "An eligible company owner or admin manages keys through /api/lineledger/companies/{slug}/api-keys using a staff bearer token. Issuing and revoking require recent password confirmation. Issue with POST and revoke with DELETE at the key’s ID."),
        ("Use a key", "Send the key in Authorization: Bearer or X-Api-Key. Grant only the abilities the client needs and store the returned plaintext securely. Issue a replacement and update the consumer before revoking the old key."),
        ("Connect an MCP client", "Use /mcp/business for questions or /mcp/business-actions for proposal workflows. API-key clients use those URLs. OAuth clients append the company slug and use the canonical HTTPS origin. Review the company and permissions during consent. Access tokens last 15 minutes and rotating refresh tokens expire after 30 days of inactivity."),
        ("Confirm proposed writes", "Business Actions needs the server’s MCP write switch and the owner’s company switch. Review the proposed document before explicitly confirming it. Proposals expire after 24 hours."),
    ],
}

# Keep unchanged workflow reference material and replace sections whose
# controls, security contract, or availability differ in PocketBase.
POCKETBASE_SECTIONS = {
    "customer-portal": {
        "How a customer signs in": "Open the company’s /pay/{company} URL, enter the customer email, and request a code. Enter the code from the email to access the linked company and contact. A generic response avoids confirming whether the address is enrolled.",
        "The links customers receive": "A document email can take the customer to the portal. Use the emailed-code sign-in when the page requests authentication. The customer sees only records for their linked contact.",
        "Paying by card": "For a supported USD invoice, a customer can pay through Stripe-hosted Checkout when the company is connected. Check the updated invoice and posted receipt after payment completes.",
    },
    "settings": {
        "Security": "Use Settings → Security to change your password, review devices and revoke sessions. Opening it can require a fresh emailed code.",
        "Confirming it is you": "Sensitive company and security screens can ask for an emailed code. Actions such as key issuance and OAuth consent can instead require recent password confirmation; the emailed code does not replace that password check.",
        "Two-factor authentication": "Staff sign in with a password followed by an emailed code. Keep the mailbox available for both sign-in and account recovery.",
        "Passkeys, password, and browser sessions": "Update your password or revoke signed-in devices from Security. Passkeys are planned for after the PocketBase migration.",
        "Organizations": "Open Organizations to view your active memberships. New company opens the US setup wizard. The person creating a company becomes its owner.",
        "API keys": "An eligible company owner or admin can issue and revoke keys through the staff API. See API & MCP for the staff endpoint and the confirmations it requires.",
        "Authorized applications": "Open Profile → Manage authorized apps to review OAuth grants and revoke apps you no longer use.",
        "Backup & export": "A company owner can create a signed backup ZIP under Settings → Backup & Export. Finish the security confirmation if prompted, wait for Ready, and download the ZIP before the seven-day expiry.",
        "Restoring a backup": "Open Restore from backup on the organization picker, upload the signed ZIP, review the preview and confirm. Restore creates a separate company. Configure fresh external credentials for that company. Full-instance recovery uses a native PocketBase backup.",
        "Online payments (Stripe)": "An owner can connect Stripe from Online payments in Company settings. A connected company can accept supported USD payments through Stripe-hosted Checkout in the customer portal.",
    },
    "site-administration": {
        "Who can get in": "The Go operator command admin:provision creates the first staff site administrator. Later grants are made in Users by a site administrator. Staff use a password and emailed code. Site Admin can ask for a fresh confirmation. The native PocketBase superuser is a separate operator identity.",
        "New registrations": "Public registration starts closed. A site administrator can open or close it in Site Admin settings. Company invitations remain tied to their invited email address.",
        "Disable an account": "Use the Users action menu to disable a staff account and record a reason. Disabling revokes its active sessions and credentials. The last eligible site administrator is protected from lockout.",
        "Help someone who is locked out": "Use the Users action menu to send a password reset email or reset two-factor enrollment when appropriate. Confirm the person controls the staff mailbox before starting recovery.",
        "Related pages": "See Self-hosting & upgrades for first administrator provisioning, PocketBase backups and the operator boundary. See Settings for staff security and company membership.",
    },
    "reports": {
        "Charts on the financial statements": "Use the financial statement tables and downloadable report files to review changes across periods. In-report charts and footer notes remain outside this build.",
        "Emailing a report": "Use Download for a one-off copy. To send a report on a schedule, save it under Memorized reports and set up the email schedule there.",
    },
    "migration": {
        "Choose an import mode": "In company setup, choose Import from QuickBooks, then select Opening balances to start from a conversion date or Full transaction history to replay the journal from a selected start date. Full history can use Journal CSV or native IIF. Before committing a step, confirm the mode and the dates.",
    },
}


US_RETIRED_SECTIONS = {
    "fundraising": ("Issue an official donation receipt", "Reports tied to this area"),
    "fixed-assets": ("Capital cost allowance (Canada)", "Dispose of an asset"),
}

US_COPY_REPLACEMENTS = {
    " — see Capital cost allowance below for the CCA class they can carry.": ".",
    ", and a View linked donation receipt link if one was spawned": "",
    "a donation, grant, or receipt": "a donation or grant",
    "Post, Void, Issue receipt, Reissue and Recognize revenue": "Post, Void and Recognize revenue",
    " A receipt spawned from a donation carries no debit account, so issuing it never re-books the gift — there is no double count.": "",
    "Donations, Grants, and, for registered charities, Donation receipts.": "Donations and Grants.",
    "plus GIFI when your organization files a T2, T5013, or T2125, and Currency": "plus Currency",
    "mapped accounts a GIFI badge, and ": "and ",
    "For a Canadian organization, map the account to a GIFI line — the CRA code it rolls up to on the GIFI statement when you file a T2, T5013, or T2125. ": "",
    ", CRA filing profile,": ",",
    ", GIFI code,": ",",
    "and the CRA GIFI catalog, ": "",
    "(seven in total;": "(six in total;",
    "plus the company profile is": "plus the company profile, is",
    "The report does not appear for Canadian organizations.": "",
    "Payroll is Canadian-only, so the override does nothing for an organization set up for another country.": "",
    "a USD rate of 1.35 means one US dollar is worth 1.35 Canadian dollars": "a CAD rate of 0.74 means one Canadian dollar is worth 0.74 US dollars",
    "in Canada 2:00 a.m. UTC falls on the previous evening — around 10 p.m. in Toronto or 7 p.m. in Vancouver during daylight time": "2:00 a.m. UTC falls on the previous evening in the continental US — around 10 p.m. in New York and 7 p.m. in Los Angeles during daylight time",
}

def us_copy(value: str) -> str:
    for before, after in US_COPY_REPLACEMENTS.items():
        value = value.replace(before, after)
    return value.strip()


def us_blocks(blocks: list[dict[str, object]]) -> list[dict[str, object]]:
    result = []
    for original in blocks:
        block = {key: us_copy(value) if isinstance(value, str) else value for key, value in original.items()}
        if block["type"] == "list":
            items = [us_copy(item) for item in block["items"]]
            items = [item for item in items if not OUT_OF_SCOPE_COPY.search(item)]
            if items:
                result.append({**block, "items": items})
        elif block["type"] == "table":
            rows = [[us_copy(cell) for cell in row] for row in block["rows"]]
            rows = [row for row in rows if not any(OUT_OF_SCOPE_COPY.search(cell) for cell in row)]
            if rows:
                result.append({**block, "rows": rows})
        elif not any(OUT_OF_SCOPE_COPY.search(str(value)) for value in block.values()):
            result.append(block)
    return result


# User-facing copy names the product Juniper Tally and uses US "check".
# The lowercase lineledger command, /api/lineledger routes, CSV columns such
# as cheque_no, and screenshot paths are identifiers and stay unchanged.
BRAND_RE = re.compile(r"\bLineLedger(?=\b|’|')")
CHEQUE_RE = re.compile(r"(?<![\w/])([Cc])heq(ue|uing|uebook)(s?)(?![\w]|\.php)")
CHEQUE_ENDINGS = {"ue": "eck", "uing": "ecking", "uebook": "eckbook"}


def brand_copy(value: object, key: str = "") -> object:
    if isinstance(value, dict):
        return {k: brand_copy(v, k) for k, v in value.items()}
    if isinstance(value, list):
        return [brand_copy(item, key) for item in value]
    if not isinstance(value, str) or key == "src":
        return value
    value = BRAND_RE.sub("Juniper Tally", value)
    return CHEQUE_RE.sub(lambda m: m.group(1) + "h" + CHEQUE_ENDINGS[m.group(2)] + m.group(3), value)


# Credits are written here; there is no Laravel source page for them.
CREDITS_PAGE = {
    "slug": "credits",
    "title": "Credits",
    "heading": "Credits",
    "subheading": "Where Juniper Tally comes from, and who made it possible.",
    "blocks": [
        {"type": "heading", "text": "Original idea and system design"},
        {"type": "paragraph", "text": "Juniper Tally is a personal, independently maintained fork of LineLedger, created by Local Foundry Inc. The original idea and the system design come from LineLedger: the double-entry ledger, the chart of accounts, the everyday sales, purchase, banking and payroll workflows, and the guides in this help center."},
        {"type": "paragraph", "text": "Many screenshots in these guides were captured from LineLedger, so some may still show its name."},
        {"type": "heading", "text": "What Juniper Tally changes"},
        {"type": "list", "ordered": False, "items": [
            "A Go and PocketBase backend that runs as one process with a SQLite database.",
            "A Vue workspace for the web app.",
            "A focus on US businesses, with US spelling and US-only features.",
            "The Juniper Tally name and branding.",
        ]},
        {"type": "heading", "text": "Independence"},
        {"type": "paragraph", "text": "Local Foundry Inc. and the original project do not sponsor, endorse, approve, or support Juniper Tally. The LineLedger name and marks belong to their respective owners and are used here only to identify the upstream project."},
        {"type": "heading", "text": "Copyright and license"},
        {"type": "list", "ordered": False, "items": [
            "Original LineLedger portions are Copyright © 2026 Local Foundry Inc.",
            "Juniper Tally modifications are Copyright © 2026 the Juniper Tally contributors.",
            "Juniper Tally is distributed under the GNU Affero General Public License, version 3, without warranty. It does not provide professional accounting, payroll, tax, or legal advice.",
            "The upstream project is at github.com/lineledger/lineledger.",
        ]},
        {"type": "heading", "text": "Open-source components"},
        {"type": "paragraph", "text": "Sign-in for MCP clients uses Ory Fosite, Copyright © Ory Corp, under the Apache License, Version 2.0."},
    ],
}


def credits_page() -> dict[str, object]:
    page = dict(CREDITS_PAGE)
    page["paragraphs"] = [str(b["text"]) for b in page["blocks"] if b["type"] == "paragraph"] + [
        str(item) for b in page["blocks"] if b["type"] == "list" for item in b["items"]
    ]
    return page


def replace_pocketbase_sections(slug: str, blocks: list[dict[str, object]]) -> list[dict[str, object]]:
    replacements = POCKETBASE_SECTIONS.get(slug)
    if not replacements:
        return blocks
    updated = []
    active = False
    found = set()
    for block in blocks:
        if block["type"] == "heading":
            heading = block["text"]
            active = heading in replacements
            updated.append(block)
            if active:
                found.add(heading)
                updated.append({"type": "paragraph", "text": replacements[heading]})
        elif not active:
            updated.append(block)
    if missing := replacements.keys() - found:
        raise ValueError(f"{slug}: missing documentation headings {sorted(missing)}")
    return updated



def build_page(path: Path) -> dict[str, object]:
    raw = path.read_text(encoding="utf-8")
    slug = path.name.removeprefix("⚡").removesuffix(".blade.php")
    heading = ""
    layout = re.search(r"<x-pages::docs\.layout\b(?P<attrs>[^>]*)>", raw, re.S)
    if layout:
        heading = attribute(layout.group("attrs"), "heading")
    subheading = ""
    if layout:
        subheading = attribute(layout.group("attrs"), "subheading")
    title = extract_title(raw) or heading or slug.replace("-", " ").title()
    guides = POCKETBASE_GUIDES.get(slug)
    if guides:
        subheading = guides[0][1]
        blocks = [
            block
            for heading_text, body in guides
            for block in ({"type": "heading", "text": heading_text}, {"type": "paragraph", "text": body})
        ]
    else:
        blocks = extract_blocks(raw)
        if slug in US_RETIRED_SECTIONS:
            start, end = US_RETIRED_SECTIONS[slug]
            headings = {block["text"]: index for index, block in enumerate(blocks) if block["type"] == "heading"}
            del blocks[headings[start]:headings[end]]
        blocks = replace_pocketbase_sections(slug, us_blocks(blocks))
        if OUT_OF_SCOPE_COPY.search(subheading):
            subheading = ""
    paragraphs = [
        str(block["text"])
        for block in blocks
        if block["type"] in {"paragraph", "callout"}
    ]
    for block in blocks:
        if block["type"] == "list":
            paragraphs.extend(str(item) for item in block["items"])
    return brand_copy({
        "slug": slug,
        "title": title,
        "heading": heading or title,
        "subheading": subheading,
        "paragraphs": paragraphs,
        "blocks": blocks,
    })


def main() -> None:
    sources = sorted(SOURCE.glob("⚡*.blade.php"))
    if not sources:
        sys.exit(f"no documentation sources found under {SOURCE}")
    pages = [build_page(path) for path in sources if path.name.removeprefix("⚡").removesuffix(".blade.php") not in RETIRED_PAGES]
    pages.append(credits_page())
    lines = [
        "// Generated from old/resources/views/pages/docs by migration/build_docs.py.",
        "// PocketBase-specific guidance is maintained in that generator.",
        "export type DocBlock =",
        "  | { type: 'heading'; text: string }",
        "  | { type: 'subheading'; text: string }",
        "  | { type: 'paragraph'; text: string }",
        "  | { type: 'list'; ordered: boolean; items: string[] }",
        "  | { type: 'table'; columns: string[]; rows: string[][] }",
        "  | { type: 'figure'; src: string; alt: string; caption: string }",
        "  | { type: 'callout'; kind: string; heading: string; text: string }",
        "  | { type: 'code'; text: string }",
        "",
        "export interface DocPage {",
        "  slug: string",
        "  title: string",
        "  heading: string",
        "  subheading: string",
        "  paragraphs: string[]",
        "  blocks: DocBlock[]",
        "}",
        "",
        "export const docPages: DocPage[] = ",
        json.dumps(pages, ensure_ascii=False, indent=2) + ";",
        "",
        "export const docBySlug = new Map(docPages.map((page) => [page.slug, page]))",
        "",
    ]
    TARGET.parent.mkdir(parents=True, exist_ok=True)
    TARGET.write_text("\n".join(lines), encoding="utf-8")
    print(f"wrote {TARGET} with {len(pages)} pages")


if __name__ == "__main__":
    main()
