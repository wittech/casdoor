import i18next from "i18next";
import {BusinessApiPanel} from "@/components/casbin/BusinessApiPanel";
import {useRequestOrganization} from "@/hooks/use-organization";
import {useAccount} from "@/hooks/use-account";
import * as Setting from "@/lib/setting";

export default function BusinessApiPage() {
  const owner = useRequestOrganization();
  const {account} = useAccount();
  return <main className="space-y-6 p-4 md:p-6">
    <div><h1 className="text-2xl font-semibold tracking-tight">{i18next.t("business-api:Business APIs")}</h1><p className="mt-1 text-sm text-muted-foreground">{i18next.t("business-api:Browse synchronized routes and review API changes")}</p></div>
    <BusinessApiPanel owner={owner} readOnly={!Setting.isAdminUser(account)} />
  </main>;
}
