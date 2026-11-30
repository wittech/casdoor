import i18next from "i18next";

export {getPricingUrl, PricingUrl} from "@/lib/setting";

/** This deployment always provides the enterprise feature set. */
export function useEdition(): string {
  return "Enterprise";
}

export function useLicenseFeatures(): string[] {
  return [];
}

export function useFeatureMissing(_featureKey: string, _edition = "Commercial"): boolean {
  return false;
}

export function getEditionText(edition: string) {
  if (edition === "Enterprise") {
    return i18next.t("system:Enterprise edition");
  }
  if (edition === "Commercial") {
    return i18next.t("system:Commercial edition");
  }
  return i18next.t("system:Community edition");
}

/** Compatibility component for settings pages; enterprise features need no activation. */
export function EditionNotice(_props: {edition?: string; message?: string}) {
  return null;
}
