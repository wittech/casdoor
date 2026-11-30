// Isolated UI fixture. Only the real panel is mounted; no deployed Casdoor is contacted.
import React from "react";
import {createRoot} from "react-dom/client";
import {BrowserRouter} from "react-router-dom";
import i18next from "i18next";
import {BusinessApiPanel} from "../src/components/casbin/BusinessApiPanel";
import "../src/index.css";

const catalog = {
  owner: "org", application: "service", environment: "production", enforcer: "org/business-api-test", version: 20261130, revision: 10,
  apis: [
    {name: "order.list", displayName: "订单列表", description: "分页查询订单，支持状态与时间范围筛选。", module: "订单管理", path: "/orders", method: "get", public: false, state: "active"},
    {name: "health", displayName: "健康检查", description: "公开的服务健康检查。", module: "系统", path: "/health", method: "get", public: true, state: "active"},
    {name: "order.legacy", displayName: "旧版订单", description: "已移除的接口保留历史记录。", module: "订单管理", path: "/legacy/orders", method: "get", public: false, state: "inactive"},
    {name: "order.review", displayName: "重新上线的订单接口", description: "重新上线后需要管理员检查。", module: "订单管理", path: "/orders/review", method: "post", public: false, state: "review"},
  ],
};
const state = {catalog, grants: {} as Record<string, string>, saves: [] as unknown[], previews: [] as string[], approvals: [] as unknown[], failSave: false, failEnvironment: ""};
(window as any).businessApiSmoke = state;
window.fetch = async(input, init = {}) => {
  const url = new URL(String(input), window.location.origin);
  let data: unknown = [];
  if (url.pathname === "/api/get-users") data = [{owner: "org", name: "alice", displayName: "Alice"}];
  if (url.pathname === "/api/get-business-api-catalogs") data = [state.catalog, {...state.catalog, environment: "staging"}];
  if (url.pathname === "/api/get-role-api-permissions") {
    if (state.failEnvironment && url.searchParams.get("environment") === state.failEnvironment) return new Response(JSON.stringify({status: "error", msg: "scope unavailable"}), {status: 503});
    state.previews.push(url.searchParams.get("user") || "");
    data = {catalog: state.catalog, rows: state.catalog.apis.map(api => ({...api, direct: state.grants[api.name] || "unset", effective: api.public ? "public" : state.grants[api.name] === "allow" ? "allow" : "deny", sources: state.grants[api.name] ? [`org/reader:${state.grants[api.name]}`] : []}))};
  }
  if (url.pathname === "/api/update-role-api-permissions") {
    const body = JSON.parse(String(init.body));
    state.saves.push(body);
    if (state.failSave) return new Response(JSON.stringify({status: "error", msg: "catalog revision conflict; reload and retry"}), {status: 409});
    state.grants = Object.fromEntries(body.grants.map(grant => [grant.api, grant.effect]));
    state.catalog.revision++;
    data = state.catalog;
  }
  if (url.pathname === "/api/approve-business-apis") {
    const body = JSON.parse(String(init.body));
    state.approvals.push(body);
    state.catalog.apis.forEach(api => { if (body.apis.includes(api.name)) api.state = "active"; });
    state.catalog.revision++;
    data = state.catalog;
  }
  return new Response(JSON.stringify({status: "ok", msg: "", data}), {status: 200});
};
await i18next.changeLanguage("zh");
createRoot(document.getElementById("root")!).render(<BrowserRouter><main className="mx-auto max-w-6xl space-y-5 p-4 md:p-6"><h1 className="text-2xl font-semibold">业务接口权限</h1><BusinessApiPanel owner="org" role={new URLSearchParams(location.search).has("catalog") ? undefined : "org/reader"} /></main></BrowserRouter>);
