import * as Setting from "@/lib/setting";

export interface BusinessApi {
  name: string;
  displayName: string;
  description: string;
  module: string;
  path: string;
  method: string;
  public: boolean;
  state: "active" | "inactive" | "review";
}

export interface ApiCatalog {
  owner: string;
  application: string;
  environment: string;
  enforcer: string;
  version: number;
  revision: number;
  updatedTime: string;
  apis: BusinessApi[];
}

export interface ApiPermissionRow extends BusinessApi {
  direct: "unset" | "allow" | "deny";
  effective: "allow" | "deny" | "public";
  sources: string[];
}

export interface RoleApiPermissions {
  catalog: ApiCatalog;
  rows: ApiPermissionRow[];
}

async function request<T>(path: string, query: Record<string, string> = {}, body?: unknown, signal?: AbortSignal): Promise<T> {
  const response = await fetch(`${Setting.ServerUrl}/api/${path}?${new URLSearchParams(query)}`, {
    method: body === undefined ? "GET" : "POST",
    credentials: "include",
    signal,
    headers: {"Content-Type": "application/json", "Accept-Language": Setting.getAcceptLanguage()},
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const result = await response.json();
  if (!response.ok || result.status !== "ok") {
    throw new Error(result.msg || `Request failed (${response.status})`);
  }
  return result.data;
}

export const getCatalogs = (owner: string, signal?: AbortSignal) => request<ApiCatalog[]>("get-business-api-catalogs", {owner}, undefined, signal);
export const getRolePermissions = (catalog: ApiCatalog, role: string, user = "", signal?: AbortSignal) => request<RoleApiPermissions>("get-role-api-permissions", {
  owner: catalog.owner, application: catalog.application, environment: catalog.environment, role, user,
}, undefined, signal);
export const saveRolePermissions = (catalog: ApiCatalog, role: string, grants: {api: string; effect: "allow" | "deny"}[]) => request<ApiCatalog>("update-role-api-permissions", {}, {
  owner: catalog.owner, application: catalog.application, environment: catalog.environment, role, baseRevision: catalog.revision, grants,
});
export const approveApis = (catalog: ApiCatalog, apis: string[]) => request<ApiCatalog>("approve-business-apis", {}, {
  owner: catalog.owner, application: catalog.application, environment: catalog.environment, baseRevision: catalog.revision, apis,
});
