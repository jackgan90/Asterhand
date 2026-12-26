export interface KaTeXRenderOptions {
  displayMode?: boolean;
  output?: "html" | "mathml" | "htmlAndMathml";
  trust?: boolean;
  strict?: boolean | "ignore" | "warn" | "error";
  throwOnError?: boolean;
  maxExpand?: number;
  maxSize?: number;
  macros?: Record<string, string>;
  globalGroup?: boolean;
}

export interface KaTeXNamespace {
  render(expression: string, element: HTMLElement, options?: KaTeXRenderOptions): void;
  renderToString?(expression: string, options?: KaTeXRenderOptions): string;
}

declare const katex: KaTeXNamespace;
export default katex;
