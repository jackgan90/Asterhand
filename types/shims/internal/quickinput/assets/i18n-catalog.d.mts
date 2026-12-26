export interface LocaleCatalogMeta {
  readonly id: string;
  readonly label: string;
  readonly htmlLang: string;
  readonly prefixes: readonly string[];
  readonly showBrandSubtitle: boolean;
}

export declare const defaultFallback: string;
export declare const locales: readonly LocaleCatalogMeta[];
export declare const catalog: Readonly<Record<string, Readonly<Record<string, string>>>>;
