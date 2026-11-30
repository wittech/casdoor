import * as React from "react";
import i18next from "i18next";
import {Link} from "react-router-dom";
import {Button} from "@/components/ui/button";
import {Input} from "@/components/ui/input";
import {Table, TableBody, TableCell, TableHead, TableHeader, TableRow} from "@/components/ui/table";
import {Tabs, TabsList, TabsTrigger} from "@/components/ui/tabs";
import {SearchableSelect} from "@/components/common/SearchableSelect";
import {SelectField} from "@/components/common/SelectField";
import {useUserOptions} from "@/hooks/use-options";
import * as Backend from "@/backend/BusinessApiBackend";
import * as Setting from "@/lib/setting";

const t = (key: string) => i18next.t(`business-api:${key}`);
const scopeKey = (catalog: Backend.ApiCatalog) => `${catalog.application}/${catalog.environment}`;

/** The same catalog drives listing, role assignment and effective-user preview. */
export function BusinessApiPanel({owner, role, readOnly = false}: {owner: string; role?: string; readOnly?: boolean}) {
  const [catalogs, setCatalogs] = React.useState<Backend.ApiCatalog[]>([]);
  const [scope, setScope] = React.useState("");
  const [catalog, setCatalog] = React.useState<Backend.ApiCatalog | null>(null);
  const [rows, setRows] = React.useState<Backend.ApiPermissionRow[]>([]);
  const [effects, setEffects] = React.useState<Record<string, Backend.ApiPermissionRow["direct"]>>({});
  const [query, setQuery] = React.useState("");
  const [state, setState] = React.useState("all");
  const [mode, setMode] = React.useState("role");
  const [user, setUser] = React.useState("");
  const [page, setPage] = React.useState(1);
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [dirty, setDirty] = React.useState(false);
  const [error, setError] = React.useState("");
  const [refresh, setRefresh] = React.useState(0);
  const users = useUserOptions(owner);
  const requestNumber = React.useRef(0);

  React.useEffect(() => {
    if (!owner) return;
    const controller = new AbortController();
    setLoading(true);
    setError("");
    setCatalog(null);
    setRows([]);
    setEffects({});
    setDirty(false);
    setCatalogs([]);
    Backend.getCatalogs(owner, controller.signal).then(items => {
      if (controller.signal.aborted) return;
      setCatalogs(items);
      setScope(previous => items.some(item => scopeKey(item) === previous) ? previous : items[0] ? scopeKey(items[0]) : "");
      if (!items.length) { setCatalog(null); setRows([]); }
    }).catch(reason => {
      if (reason.name !== "AbortError") setError(reason.message);
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [owner, refresh]);

  React.useEffect(() => {
    setCatalog(null);
    setRows([]);
    setEffects({});
    setDirty(false);
    const selected = catalogs.find(item => item.owner === owner && scopeKey(item) === scope);
    if (!selected) return;
    const controller = new AbortController();
    const current = ++requestNumber.current;
    setLoading(true);
    setError("");
    setPage(1);
    if (role && mode === "user" && !user) { setCatalog(selected); setRows([]); setLoading(false); return () => controller.abort(); }
    const promise = role
      ? Backend.getRolePermissions(selected, role, mode === "user" ? user : "", controller.signal)
      : Promise.resolve({catalog: selected, rows: selected.apis.map(api => ({...api, direct: "unset" as const, effective: "deny" as const, sources: []}))});
    promise.then(result => {
      if (controller.signal.aborted || current !== requestNumber.current) return;
      setCatalog(result.catalog);
      setRows(result.rows);
      setEffects(Object.fromEntries(result.rows.map(row => [row.name, row.direct])));
      setDirty(false);
    }).catch(reason => {
      if (reason.name !== "AbortError") setError(reason.message);
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [catalogs, scope, role, mode, user, owner]);

  const canLeave = React.useCallback(() => !dirty || window.confirm(t("Discard unsaved changes?")), [dirty]);
  React.useEffect(() => {
    if (!dirty) return;
    const unload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    const navigate = (event: MouseEvent) => {
      const anchor = (event.target as Element)?.closest?.("a[href]");
      if (anchor && !canLeave()) { event.preventDefault(); event.stopPropagation(); }
    };
    let previousIndex = window.history.state?.idx;
    let previousState = window.history.state;
    let previousUrl = window.location.href;
    let restoringIndex: number | undefined;
    const back = (event: PopStateEvent) => {
      const nextIndex = event.state?.idx;
      if (restoringIndex !== undefined) { restoringIndex = undefined; event.stopImmediatePropagation(); return; }
      if (!canLeave()) {
        event.stopImmediatePropagation();
        const delta = previousIndex - nextIndex;
        if (Number.isInteger(delta) && delta !== 0) { restoringIndex = previousIndex; window.history.go(delta); }
        else { window.history.replaceState(previousState, "", previousUrl); }
        return;
      }
      previousIndex = nextIndex;
      previousState = event.state;
      previousUrl = window.location.href;
    };
    window.addEventListener("beforeunload", unload);
    document.addEventListener("click", navigate, true);
    window.addEventListener("popstate", back, true);
    return () => { window.removeEventListener("beforeunload", unload); document.removeEventListener("click", navigate, true); window.removeEventListener("popstate", back, true); };
  }, [dirty, canLeave]);

  const change = (callback: () => void) => { if (canLeave()) { setDirty(false); callback(); } };
  const save = async() => {
    if (!catalog || catalog.owner !== owner || scopeKey(catalog) !== scope || !role || saving) return;
    setSaving(true); setError("");
    try {
      const grants = rows.filter(row => row.state === "active" && !row.public && effects[row.name] !== "unset")
        .map(row => ({api: row.name, effect: effects[row.name] as "allow" | "deny"}));
      await Backend.saveRolePermissions(catalog, role, grants);
      setDirty(false); setRefresh(value => value + 1);
      Setting.showMessage("success", i18next.t("general:Successfully saved"));
    } catch (reason) { setError(reason instanceof Error ? reason.message : t("Request failed")); }
    finally { setSaving(false); }
  };
  const approve = async(name: string) => {
    if (!catalog || catalog.owner !== owner || scopeKey(catalog) !== scope || saving) return;
    setSaving(true); setError("");
    try { await Backend.approveApis(catalog, [name]); setRefresh(value => value + 1); }
    catch (reason) { setError(reason instanceof Error ? reason.message : t("Request failed")); }
    finally { setSaving(false); }
  };

  const filtered = rows.filter(row => (state === "all" || row.state === state) &&
    `${row.name} ${row.displayName} ${row.path} ${row.description} ${row.module} ${row.method}`.toLowerCase().includes(query.toLowerCase()));
  const count = Math.max(1, Math.ceil(filtered.length / 50));
  const shown = filtered.slice((Math.min(page, count) - 1) * 50, Math.min(page, count) * 50);

  return (
    <section className="space-y-4" aria-label={t("API permissions")}>
      <div className="flex flex-wrap items-end gap-3">
        <label className="min-w-[240px] flex-1 space-y-1 text-sm">
          <span>{t("Application and environment")}</span>
          <SearchableSelect value={scope} disabled={loading || saving} onChange={value => change(() => setScope(value))}
            options={catalogs.map(item => ({value: scopeKey(item), label: `${item.application} · ${item.environment}`}))} />
        </label>
        <Button variant="outline" disabled={loading || saving} onClick={() => change(() => setRefresh(value => value + 1))}>{t("Refresh")}</Button>
        {role && mode === "role" && !readOnly && <Button disabled={!dirty || loading || saving} onClick={save}>{saving ? t("Saving") : t("Save permissions")}</Button>}
      </div>
      {role && <Tabs value={mode} onValueChange={value => change(() => setMode(value))}>
        <TabsList><TabsTrigger value="role">{t("Role permissions")}</TabsTrigger><TabsTrigger value="user">{t("User preview")}</TabsTrigger></TabsList>
      </Tabs>}
      {role && mode === "user" && <label className="block max-w-lg space-y-1 text-sm"><span>{t("Select user")}</span>
        <SearchableSelect value={user} onChange={setUser} options={users} placeholder={t("Select user")} disabled={saving} />
      </label>}
      {error && <div role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 p-3 text-sm text-destructive">{error} {error.includes("conflict") && <span>{t("Refresh before retrying a conflict")}</span>}</div>}
      {!catalogs.length && !loading && !error && <p className="py-8 text-sm text-muted-foreground">{t("No catalog. Run the API synchronization command in Midway first.")}</p>}
      {catalog && <>
        <div className="flex flex-wrap items-center justify-between gap-2 text-sm text-muted-foreground">
          <span>{t("Version")} {catalog.version} · {t("Revision")} {catalog.revision} · {rows.length} {t("APIs")}</span>
          <Link to={`/enforcers/${catalog.enforcer}`} className="underline-offset-4 hover:underline">{t("View enforcer")}</Link>
        </div>
        <p className="text-sm text-muted-foreground">{role ? t("Unset grants no direct access. Matching explicit denies override allows across enabled roles.") : t("Synchronization registers APIs only. Assign access on each role page.")}</p>
        <div className="flex flex-wrap gap-3">
          <Input value={query} onChange={event => { setQuery(event.target.value); setPage(1); }} placeholder={t("Search APIs, paths or descriptions")} aria-label={t("Search APIs, paths or descriptions")} className="max-w-xl" />
          <SelectField value={state} onChange={value => { setState(value); setPage(1); }} className="w-44" options={["all", "active", "review", "inactive"].map(value => ({id: value, name: t(value)}))} />
        </div>
        <div className="overflow-x-auto rounded-lg border" aria-busy={loading}>
          <Table>
            <TableHeader><TableRow>
              <TableHead>{t("API")}</TableHead><TableHead>{t("Route")}</TableHead><TableHead>{t("State")}</TableHead>
              {role && <><TableHead>{t("Direct access")}</TableHead><TableHead>{t("Effective access")}</TableHead></>}
              {!role && <TableHead>{i18next.t("general:Action")}</TableHead>}
            </TableRow></TableHeader>
            <TableBody>{shown.map(row => <TableRow key={row.name}>
              <TableCell className="min-w-[220px] max-w-md align-top"><div className="font-medium">{row.displayName || row.name}</div><div className="break-all text-xs text-muted-foreground">{row.name} · {row.module}</div><p className="mt-1 whitespace-pre-wrap break-words text-sm text-muted-foreground">{row.description}</p></TableCell>
              <TableCell className="min-w-[180px] max-w-sm align-top"><span className="text-xs font-semibold uppercase">{row.method}</span><div className="break-all text-sm">{row.path}</div></TableCell>
              <TableCell className="align-top"><span className={row.state === "review" ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground"}>{t(row.state)}</span>{row.public && <div className="text-xs">{t("public")}</div>}</TableCell>
              {role && <>
                <TableCell className="min-w-[150px] align-top">{mode === "role" && !readOnly && row.state === "active" && !row.public
                  ? <SelectField value={effects[row.name] || "unset"} disabled={loading || saving} onChange={value => { setEffects(current => ({...current, [row.name]: value as Backend.ApiPermissionRow["direct"]})); setDirty(true); }} options={["unset", "allow", "deny"].map(value => ({id: value, name: t(value)}))} />
                  : t(row.public ? "public" : row.direct)}</TableCell>
                <TableCell className="min-w-[170px] align-top"><div>{t(row.effective)}</div><div className="mt-1 break-all text-xs text-muted-foreground">{row.sources.join("\n")}</div>{dirty && <span className="text-xs text-muted-foreground">{t("Saved result; save to recalculate")}</span>}</TableCell>
              </>}
              {!role && <TableCell className="align-top">{row.state === "review" && !readOnly && <Button size="sm" variant="outline" disabled={saving || loading} onClick={() => approve(row.name)}>{t("Approve reactivation")}</Button>}</TableCell>}
            </TableRow>)}</TableBody>
          </Table>
          {!shown.length && <p className="p-8 text-center text-sm text-muted-foreground">{loading ? t("Loading") : t("No matching APIs")}</p>}
        </div>
        <div className="flex items-center justify-end gap-3 text-sm"><Button variant="outline" size="sm" disabled={page <= 1} onClick={() => setPage(value => value - 1)}>←</Button><span>{Math.min(page, count)} / {count}</span><Button variant="outline" size="sm" disabled={page >= count} onClick={() => setPage(value => value + 1)}>→</Button></div>
      </>}
    </section>
  );
}
