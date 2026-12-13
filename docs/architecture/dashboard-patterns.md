# Dashboard coding patterns

Architecture reference for Beacon, split out of the former `CLAUDE.md` so agents load it only when working on this area. Index: `AGENTS.md`.

## Coding patterns — Dashboard

### Reactive expand/select state
Use `reactive<Record<string, boolean>>`, not `ref<Set>` — Vue 3 doesn't reliably track Set mutations:
```typescript
const expanded = reactive<Record<string, boolean>>({});
function toggleExpand(id: string) {
  if (expanded[id]) delete expanded[id];
  else expanded[id] = true;
}
```

### API calls in parallel
```typescript
const [devices, companies] = await Promise.all([api.devices.list(), api.companies.list()]);
```

### `loading` ref must start `true` on an edit page, not `false`
A real bug found on `PatchPolicyFormPage.vue` and copy-pasted across four other full-page edit forms: `const loading = ref(false)` plus sequential preliminary fetches (companies/devices/groups/timezone) before `loading.value = true` meant the form rendered blank, then "Loading…", then real data — three renders, two visible flickers. Fix, applied everywhere this pattern exists:
```typescript
const loading = ref(!isNew.value); // never a bare false on an edit page

onMounted(async () => {
  const [companiesRes, devicesRes, groupsRes] = await Promise.allSettled([
    api.companies.list(), api.devices.list(), api.groups.list(),
  ]); // parallelized, not sequential — Promise.allSettled preserves each
      // fetch's independent "swallow failure, leave empty" behavior
  // ...then the real record fetch, gated on !isNew.value.
});
```
Verified live with Playwright (artificial 400ms delay, DOM sampled every 100ms) — the old code showed the blank-then-flicker sequence exactly as reported; the fix showed only "Loading…" throughout.

### Scroll-spy nav (one-page-with-anchor-nav, e.g. DeviceDetailPage)
`IntersectionObserver` rooted at `.page` (the app's real scroll container, not `window`), thin top-of-viewport detection band:
```typescript
scrollSpy = new IntersectionObserver((entries) => {
  const visible = entries.filter(e => e.isIntersecting);
  if (visible.length === 0) return;
  const topMost = visible.reduce((a, b) => a.boundingClientRect.top <= b.boundingClientRect.top ? a : b);
  activeSection.value = topMost.target.id.replace('ddev-sec-', '');
}, { root, rootMargin: '-16px 0px -70% 0px', threshold: 0 });
```
Doesn't touch the URL on scroll — only an explicit nav-item click does, via `router.replace`. **Bottom-of-scroll edge case**: a short trailing section can lose the topmost-visible tie-break even when fully scrolled down, since a taller preceding section still overlaps the detection band too. Fixed by explicitly forcing the last section active when `root.scrollTop + root.clientHeight >= root.scrollHeight - 2`, checked both inside the IO callback and in a `scroll` listener deferred via `setTimeout(fn, 0)` (covers the case where the final scroll increment changes no element's `isIntersecting` at all). `.page` is a persistent app-wide element — remove the `scroll` listener explicitly in `onUnmounted`.

### Policy list includes monitors
`GET /v1/admin/policies` returns `Policy[]` with `.monitors` already embedded — no second round-trip needed.

### New-vs-existing nested resource: defer-and-batch, or hit immediately
Established across every many-to-many nested relationship in this codebase (Component Companies/Variables, Policy Monitors/Targets, Group Members): on a `/new` page, every add/remove/edit is a local array mutation with zero API calls until the parent's own Save, which POSTs the parent then loops the accumulated items. On an edit page (real parent id in hand), every nested add/remove/edit hits its own endpoint immediately — no separate save step. A `removeAll`-style bulk action loops individual best-effort `DELETE`s rather than needing a dedicated bulk endpoint (self-hosted scale).

### Add-item flyout (multi-select, stays open across picks)
The `.sf-overlay`/`.sf-panel` right-side flyout (search + per-row Add/Remove toggle), originated in `ComponentFormPage.vue`'s Companies section, is now reused verbatim (same class names, duplicated per convention) anywhere a record needs "pick several of X" — Group members, Policy Device Groups, Policy/Job Targets. Full markup/CSS in STYLE.md.

### Settings list (`.pf-monitors`): label outside the box, always add an empty state
A section label must be a sibling above `.pf-monitors`, not a child (that element has no internal top-left padding). Any list with a `.pf-tbl-head` header needs a `v-if="!items.length"` empty-state branch, or a zero-row list renders as a bare header with nothing below it. Full markup in STYLE.md.

### Adding a new check_type to the Add Monitor drawer (PolicyFormPage)
Established over many check types added across sessions — each touches the same ~9 spots, always in this order: `checkTypeOptions` entry → `LocalMonitor` interface fields → `monPanel.form` defaults/reset/populate → `buildConfig()` → the `onMounted` config-parse mirror of `buildConfig()` → a `xSummary(m)` helper + switch case → matching cases in `GlobalPoliciesPage.vue` (duplicated, not shared) → a new `.chip-{type}` CSS color (palette is 10+ colors deep, check existing chips first) → the new UI block before the shared period/interval/priority row. Type-specific side effects on switching type go through `selectCheckType(ct)`, not an inline `@click`. Optional numeric fields use a checkbox toggling the value to `null` (meaning "condition disabled"), not a separate boolean flag.
