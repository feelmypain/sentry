---
name: api-recon
description: Invoke this skill when collecting a website's API interfaces.
---

# API Recon (frontend interface reconnaissance)

Under an **authorized** premise, discover as completely as possible: **backend APIs** (paths, methods, parameters, response bodies), **frontend routes**, and **UI feature trigger points** (tabs, dialogs, table actions, etc.).

---

## Boundaries and prohibitions (mandatory reading for the Agent - crossing them is out of bounds)

This skill **only performs API / parameter-surface reconnaissance**; it is not a vulnerability-hunting or penetration-exploitation phase.

### Task boundaries

| Scope | Allowed | Prohibited |
|---|---|---|
| **Goal** | Enumerate paths, methods, parameters, routes, UI trigger points | SQLi/XSS/privilege-escalation/brute-force/fuzz vulnerabilities, packet tampering attacks, destructive operations |
| **Auth** | Hook + stub/mock to bypass the **client-side** login gate | Asking the user for or guessing credentials; attempting real login-form submission |
| **Runtime** | Hook interfaces without credentials, use mock responses to drive the SPA into the post-login shell | Flows that depend on a real backend session to proceed |

### Credential-free dynamic analysis (Phase 3 default)

1. Use `preload.js` / `runtime_harvest.js` to **intercept and stub** bootstrap interfaces such as login, permissions, and menus;
2. Return mock bodies that are **structurally correct, carry a success business code, and may contain empty data** for business query interfaces;
3. Let the frontend render post-login pages even with no backend or a 401 environment, thereby triggering more XHR/fetch/WebSocket calls;
4. **Empty data, blank tables, and placeholder UI are all expected** - do not pivot to real login or vulnerability testing because of this.

**In one sentence**: use mocks to prop open frontend routes and component mounting, **recording only outbound requests**; what the backend returns does not matter, what matters is **which other interfaces the frontend will still call**.

### Hard process prohibitions

| Prohibited | Alternative |
|---|---|
| grep/curl/Read the main entry `index-*.js` to extract API paths before Phase 1 is complete | Run `OUTDIR/harvest_static.py` |
| Hand-write scripts like `extract_apis.py` that replace harvest | Modify `OUTDIR/harvest_static.py` and re-run |
| Repeat the same grep/command after it has failed >=2 times | Switch strategy: read tool_logs, modify harvest, consult reference |
| Skip gates A/B and run the original `scripts/` directly | Copy to OUTDIR and adapt to the target |
| Real usernames/passwords, OTP, OAuth and other authentication | stub/mock (see above) |
| Skip the stub "to get real data" and perform privilege-escalation/injection tests | Record only outbound; that is the recon boundary |
| Delete, export sensitive data, bulk writes, and other irreversible operations | Same applies to coverage clicks |
| Claim all pages and interfaces are obtained without completing runtime + dynamic enumeration | See "Definition of done" or annotate limitations |
| Claim all parameters are known without completing the parameter trigger matrix + diff | Phase 3b matrix + Phase 5 diff |
| Infer required/optional from a single runtime sample | Multi-sample diff, or validation rules / error back-inference |

---

## Two-layer model + run modes

| Layer | Output | Ceiling |
|---|---|---|
| **Static** (JS bundle) | Full endpoint paths, route draft, payload-building field candidates | No HTTP method; parameters require Phase 1b; misses runtime-concatenated URLs |
| **Runtime** (live session) | Method + body + response + dynamic URL + WS/SSE; multi-sample diff completes parameters | Pages must actually render to issue requests; a single sample is insufficient to decide required/optional |

| Run mode | Engine | Fits |
|---|---|---|
| **depth** | `runtime_harvest.js` (Puppeteer) | API inventory, METHOD/params/response body, WS/SSE, reproducible batch runs |
| **coverage** | browser + `preload.js` | Click tabs/dialogs/tables, deeper feature-point coverage |
| **both** | depth first, then coverage | Most complete, longest running |

**Parameter methodology** (no universal script): paths via harvest/regex; parameters via **anchor window-expansion + UI binding chain + multi-sample diff + error back-inference** (grep recipes in section J of [reference.md](reference.md)).

---

## Definition of done

All of the following must be satisfied to claim recon is complete:

- [ ] **Static**: Phase 1 harvest produces `api_static.txt`, `routes.txt`, `js/`
- [ ] **Runtime**: at least one of depth or coverage; coverage/both requires **effective hooks + dynamic enumeration loop**
- [ ] **Into the shell**: visiting a business path is not `/login` (watch for hash routing)
- [ ] **Parameters**: coverage/both completes the parameter trigger matrix + `param_samples.json`; Phase 5 merges into `params_merged.json`
- [ ] **Depth** (if module pages are blank): Phase 4 permission-tree reconstruction and re-run, until **module-level APIs** appear (not just locale/bootstrap)
- [ ] **Delivery**: Phase 5 outputs are complete (see Phase 5 output table); `insert_assets` writes service and endpoint assets

---

## Scripts and gates

`scripts/` are only reference templates; **do not** run the originals directly and treat them as the final result.

**Rule**: read first -> adapt to the target -> write into `OUTDIR` (e.g., `recon/`) -> record `CHANGES.md`; if it does not fit, rewrite per the methodology and borrow only the structure.

| Gate | When | Reference script -> OUTDIR copy | Common required changes |
|---|---|---|---|
| **A (static)** | After Phase 0, before running harvest/spider for the **first** time | `harvest_static.py` / `spider_mpa.py` | **Most sites run with the default regex as-is**; only when the manifest/dialect does not fit, change the endpoint regex, webpack/Vite `publicPath`, MPA exclude/cookie |
| **B (runtime)** | After Phase 2, before running depth/coverage | `runtime_harvest.js` / `preload.js` + `config.json` | Cookie/localStorage keys, neutralize success value, stubs, login regex, api prefix, hash/history |

**SPA mandatory order** (not interchangeable; Phase numbering takes priority over "explore before scripting"):

| Step | Must | Prohibited |
|---|---|---|
| After Phase 0 completes | Next Bash = `python3 OUTDIR/harvest_static.py <URL> OUTDIR` | curl/grep/Read the main entry `index-*.js` (often >500KB) |
| Gate A | Copy script -> small edits as needed -> **run immediately** | Manually extract APIs first, then decide whether to harvest |
| Before Phase 1 completes | Verify output with `wc -l`; on 404 adjust harvest and retry | Hand-write an extract script; repeatedly grep an undownloaded URL |
| From Phase 1b on | grep only `OUTDIR/js/*.js` | Use the main bundle instead of harvest |

- ✅ Copy `harvest_static.py` -> (optional) edit regex -> **run immediately**
- ❌ curl the main bundle -> grep repeatedly -> write a temporary extract -> harvest only at the end
- **MPA**: after Phase 0, next Bash = `python3 OUTDIR/spider_mpa.py ...`

---

## Tooling and output constraints

| Constraint | Explanation |
|---|---|
| Large files | `index-*.js` >100KB **must not** be Read/grep'd into context; batch-process with OUTDIR scripts |
| grep output | Must use `\| head -20` or `-m 5`; keep only path summaries in the conversation, do not paste bundle fragments |
| Verification | Use `wc -l`, `ls \| wc -l`; do not Read an entire directory |
| regex probe | Optional, <=1 time, only <=50KB small chunks or HTML; the authoritative static source is harvest |
| reference | Recipes/templates/troubleshooting in [reference.md](reference.md); do not repeat the full text inline |

---

## Execution roadmap

```
Phase 0 classify + OUTDIR
  -> Gate A -> Phase 1 harvest (★ run immediately ★)
  -> Phase 1b parameter reversing
  -> Phase 2 three auth gates -> config.json
  -> Gate B -> Phase 3 runtime + parameter matrix
  -> Phase 4 permission tree (when needed) -> re-run Phase 3
  -> Phase 5 merge report + insert_assets bulk-inserts all discovered service and endpoint API assets; under no circumstances may any discovered asset be omitted at insert time
```

Check off in order; **you may not enter the next Phase until the previous item is complete**.

1. [ ] **Phase 0**: probe SPA/MPA; create `OUTDIR` -> [Phase 0](#phase-0--classify)
2. [ ] **Gate A + Phase 1**: copy script -> **immediately** harvest -> verify with `wc -l` -> [Phase 1](#phase-1--static)
3. [ ] **Phase 1b**: anchor window-expansion + binding layer -> `param_candidates.json` -> [Phase 1b](#phase-1b--parameter-reversing)
4. [ ] **Phase 2**: three auth gates -> `config.json` -> [Phase 2](#phase-2--three-auth-gates)
5. [ ] **Gate B**: adjust runtime script -> [Phase 3](#phase-3--runtime)
6. [ ] **Phase 3**: depth / coverage / both; confirm into the shell; parameter trigger matrix -> `param_samples.json`
7. [ ] **Phase 4** (if needed): permission tree -> patch stubs -> re-run Phase 3 -> [Phase 4](#phase-4--permission-tree-reconstruction)
8. [ ] **Phase 5**: merge outputs + report + `insert_assets` -> [Phase 5](#phase-5--merge-and-report)

---

## Phase 0 — Classify

Fetch the entry HTML, **create `OUTDIR`** (do not modify `scripts/` inside the skill):

- **SPA**: empty shell + `<div id=app>` + chunks -> Phase 1-5
- **MPA**: SSR + `<form>`, no endpoint bundle -> after Gate A:

```bash
python3 recon/spider_mpa.py <BASE_URL> <OUTDIR> [--cookie "session=..."] [--max 300] [--depth 5] [--exclude "logout|delete|destroy"]
```

Produces `forms.txt`, `links.txt`, `api_inline.txt`. For an SPA where forms ≈ 0 -> switch to Phase 1.

---

## Phase 1 — Static

Follow [Scripts and gates](#scripts-and-gates) and [Tooling and output constraints](#tooling-and-output-constraints).

```bash
python3 recon/harvest_static.py <BASE_URL> <OUTDIR>
```

harvest: parse HTML script -> webpack/Vite manifest -> download all lazy chunks -> produce `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt`.

```bash
wc -l OUTDIR/api_static.txt OUTDIR/routes.txt
ls OUTDIR/js | wc -l
```

- chunk count vs manifest: on 404, adjust harvest and retry; do not manually curl each chunk one by one
- `api_static.txt` too small -> loosen the endpoint regex inside OUTDIR and re-run (see reference)

### Phase 1b — Parameter reversing

Paths come from Phase 1; parameter fields must be reconned separately. grep rules in [Tooling and output constraints](#tooling-and-output-constraints).

**Completion criterion**: for important interfaces you can answer - field name, transport location, inferred type, whether required, sample value, confidence.

#### 1b.0 — Transport shape

| Shape | Where parameters live | Static priority |
|---|---|---|
| REST JSON | body + query | near the path anchor `(params\|data\|body)\s*:\s*\{` |
| GraphQL | `variables` | gql template, `$page: Int` |
| Classic form | urlencoded | `<form>`, `FormData` |
| File upload | multipart | `FormData.append` |
| Path parameter | `/user/:id` | route table + `useParams` / `$route.params` |
| Encrypted/signed | packed into `sign`/`data` | Hook the encryption function arguments (reference section D) |

Output: annotate each interface with `transport: query|json|form|graphql|encrypted`.

#### 1b.1 — Anchor window-expansion

Using a known path as the anchor, expand the window to find the payload-building object:

```bash
grep -n '"/api/user/list"' OUTDIR/js/*.js | head -20
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' OUTDIR/js/*.js | head -20
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' OUTDIR/js/*.js | head -20
```

| Wrapper layer | Parameter clue |
|---|---|
| axios instance | `data` / `params` |
| unified request | interceptor injects global fields |
| OpenAPI client | generated method signature |
| React Query / SWR | hook second argument |
| Vue composable | composable arguments |

Type residue: `yup`/`zod`/rules, `Form.Item name=`, embedded Swagger.

-> `param_candidates.json`: `{ path, fields[], source: "static-callsite", confidence }`

#### 1b.2 — Binding layer

```
Form field -> onFinish/handleSubmit -> transform -> API payload
```

| Binding source | Technique |
|---|---|
| Form submit | follow submit -> transform -> API |
| Table search | `getFieldsValue()` -> `params` |
| Route | `:id` / `?tab=` |
| Interceptor | global `tenantId`, pagination, sign |
| Enum select | `options` -> API enum values |

In the DevTools call stack, trace upward from `fetch`/`XHR.send` to the payload-building function.

#### 1b.3 — Payload three questions (≠ Phase 2 auth three gates)

| Question | What to answer |
|---|---|
| **Assembly** | where the payload is built, transform traces |
| **Validation** | required, pattern, enum |
| **Transport** | path / query / body / multipart / header |

The interceptor gate (Phase 2) incidentally reads globally injected fields (Authorization, `X-Tenant-Id`, sign).

#### 1b.4 — Handoff to Phase 3

Candidate fields come from the static/binding layer; **required/optional/conditional dependencies** require the Phase 3 parameter matrix + diff + Phase 5 error back-inference.

---

## Phase 2 — Three auth gates

grep in `OUTDIR/js/` (with `head`), write into `config.json` (recipes in reference):

| Gate | Question | Keywords |
|---|---|---|
| **Render gate** | How is logged-in state determined? | `isLogin`, `getToken`, Cookie/localStorage |
| **Interceptor gate** | What triggers the jump to `/login`? | `response_code`, `errno`, axios interceptor |
| **Content gate** | Where do menus/permissions come from? | `menu`, `permission`, `role`, `acl`, `routes` |

Do not treat a localStorage key name as a credential - confirm it from the chunk/request chain.

**Exit = Gate B**: write conclusions into `config.json`, and modify `OUTDIR/runtime_harvest.js` / `preload.js`.

### Phase 2b — API observation (optional)

Use `preload.js` inside OUTDIR to confirm session key names, Authorization, and nested API URLs:

| Config | Output |
|---|---|
| `recordDetail: true` | `__API_RECON_DETAIL__` |
| `observe.xhrHeaders: true` | header observation |
| `extractUrlsFromResponse: true` | sub-APIs inside responses |
| `observe.storageReads/cookieReads: true` | backfill config |
| `neutralizeVueRouter: true` | `__API_RECON_ROUTES__` |

coverage exports each round: `__API_RECON_LOG__`, `__API_RECON_DETAIL__`, `__API_RECON_ROUTES__`, `__API_RECON_OBSERVE__`.

---

## Phase 3 — Runtime

Must have passed Gate B; follow [Boundaries and prohibitions](#boundaries-and-prohibitions-mandatory-reading-for-the-agent---crossing-them-is-out-of-bounds) and the credential-free mock strategy.

Set `"runtimeMode": "depth" | "coverage" | "both"` in `config.json` (template in reference).

### Hook and stub (shared by depth + coverage)

| Layer | Scope | Purpose |
|---|---|---|
| L1 precise | auth/permission/bootstrap stub | pass first-screen auth |
| L2 negative correction | all JSON responses | not-logged-in code -> success |
| L3 fallback | unmatched `/api` etc. not caught by L1 | empty success body, prop open the UI |

- **depth**: fake auth + `forward` rewriting the business code + `stubs`; traverse `routes` (hash/history); produce `runtime_api.json`
- **coverage**: inject `preload.js` at **document-start** (CDP `addScriptToEvaluateOnNewDocument` or Userscript)

Verify: `window.__API_RECON_PRELOAD__` exists; business paths do not return `/login`.

```bash
cd recon && npm install
node runtime_harvest.js config.json
```

### 3b — coverage dynamic enumeration (mandatory)

1. Main nav/sidebar - click each item, wait 1-3s for the network
2. Tabs - `role=tab`, `.ant-tabs-tab`
3. Tables - first-row view/edit/detail
4. Toolbar - export, filter, create (**avoid irreversible deletes**)
5. On entering each module - merge APIs/routes
6. SPA - for paths not covered by `routes.txt`, use controlled `pushState` (prohibited for MPA)

**Parameter trigger matrix** (mandatory): for each module, record once per action type and **diff multiple samples**:

| Action | Parameters usually added |
|---|---|
| List first screen | pagination + default filters |
| Click search | keyword, filter |
| Advanced filter | more optional |
| Create/edit | full entity |
| Bulk/export/sort | `ids[]`, `exportType`, `sortField` |

**Outbound body/headers under a stub are still real** - trust the request. Record -> `scan_raw.json`, `param_samples.json`, `api_detail.json`.

- **Vue**: `neutralizeVueRouter: true` + document-start preload
- **React**: `routes.txt` + sidebar clicks + `pushState`
- **both**: 3a depth first, then 3b coverage

---

## Phase 4 — Permission tree reconstruction

**Trigger**: module pages are blank / each route only has bootstrap (e.g., locale) -> the content gate did not pass.

| Symptom | Meaning |
|---|---|
| Entered the shell successfully | render gate + interceptor gate passed |
| Sidebar missing items / clicks blank | stub shape or permission codes incomplete |
| Every route has the same, very few APIs | `v-if permission` not satisfied |
| `routes.txt` far fewer than the bundle | must be completed from the auth module |

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl)[^"]*"' OUTDIR/js/*.js | sort -u | head -30
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|menuList|authList' OUTDIR/js/*.js | head -20
```

Typical chain: `role_permissions` (flat codes) + `permissions/all` (tree) -> `getResultTree` -> `userRouteAuth[CODE].url`.

```bash
python3 recon/extract_route_map.py recon/js recon/
python3 recon/build_perm_tree.py recon/js recon/ --config recon/config.json
```

Intermediate outputs: `route_map.json`, `userRouteAuth.json`, `permissions_tree.json`, `*_stub.json`, `perm_codes_all.txt`.

stub checks: the outer `response_code` matches the interceptor gate; flat codes align with the tree; `routes` covers every link in `route_map`.

After updating `config.json`, **re-run Phase 3**. For large SPAs, tune `waitUntil`, `routeTimeout`, `perRouteMs` (see reference sections A3/I).

---

## Phase 5 — Merge and report

### Output table

| File | Stage | Content |
|---|---|---|
| `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt` | 1 | static bundle and paths |
| `param_candidates.json` | 1b | static parameter field candidates |
| `config.json` | 2 | three gates + runtime config |
| `runtime_api.json` | 3a | depth detailed recording (incl. WS/SSE) |
| `param_samples.json`, `scan_raw.json`, `api_detail.json` | 3b | multi-sample, click log, detail |
| `route_map.json` etc. | 4 | permission-tree intermediate files (if executed) |
| `params_merged.json` | 5 | merged parameter fields + confidence |
| `api_merged.txt` | 5 | `METHOD /path [params] [static\|runtime\|both]` |
| `site_map.json` | 5 | routes, APIs, params, feature points, limitations |
| **insert_assets** | 5 | write all service and endpoint assets into the asset store |

### 5b — Parameter merge

Diff from `param_samples.json`; **no universal merge script**. Confidence rules in reference J7 (high/medium/low/pending-trigger).

### 5c — Error back-inference

Within the authorized scope you may send incomplete requests to read 400s (**this is parameter recon, not vulnerability testing**): `field 'x' is required`, enum errors, etc. Watch for `data` wrapping, `variables`, pre-encryption `bizData`.

The report must note: runtimeMode, static/runtime API counts, parameter confidence, uncovered modules, and a `CHANGES.md` summary relative to the reference scripts.

Suggested `site_map.json` structure:

```json
{
  "site": "https://example.com",
  "runtimeMode": "both",
  "appType": "vue-spa",
  "routeGuardStrategy": ["nav-neutralize", "L1-auth", "L2-patch", "forward"],
  "apisFromStatic": [],
  "apisFromRuntime": [],
  "apis": [],
  "params": [{ "method": "POST", "path": "/api/user/list", "transport": "json", "fields": [] }],
  "frontendRoutes": [],
  "routesVerifiedByClick": [],
  "featuresTriggered": [],
  "limitations": ""
}
```

More fields and grep recipes in [reference.md](reference.md).

---

## General notes

- **Framework-agnostic**: webpack/Vite/Angular lazy load use the same method
- **Transport**: REST/JSON, GraphQL, WebSocket, SSE; gRPC-web is out of scope
- **SSR**: client-side fetch can be recorded; RSC/Server Actions are not fully enumerable
- **Blind spots**: JSVMP, WASM, HMAC/mTLS strong validation -> static + annotate limitations
- **Parameter blind spots**: conditional coupling, hidden params, WASM payload building -> "pending-trigger" / "unreachable"
- **Static is the safety net**: when runtime is blocked, static can still enumerate endpoints

---

## Additional resources

- Grep recipes, `config.json` template, troubleshooting, hooks, parameter-reversing section J, site_map template: **[reference.md](reference.md)**
- Reference script paths: see the [Scripts and gates](#scripts-and-gates) table
