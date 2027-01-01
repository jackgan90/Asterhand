export declare const MAX_RICH_TEXT_LENGTH: number;
export declare const MAX_RICH_TEXT_MARKERS: number;

export interface MarkdownLabels {
  codeDefault?: string;
  copyCode?: string;
  tableLabel?: string;
  copyTable?: string;
  copyText?: string;
  copySource?: string;
}

export interface MarkdownMathRenderer {
  render(token: {kind: string; text: string; raw?: string; display?: boolean}): Node;
}

export interface RenderMarkdownOptions {
  target?: Element | DocumentFragment | null;
  copy?: ((text: string, button: HTMLButtonElement, kind: "code" | "table" | "plain" | "source") => void) | null;
  math?: MarkdownMathRenderer | null;
  parseMath?: boolean;
  streaming?: boolean;
  bindCopy?: ((button: HTMLButtonElement, source: string, kind: "table" | "code",
    copy: RenderMarkdownOptions["copy"]) => void) | null;
  maxLength?: number;
  maxMarkers?: number;
  maxTableCells?: number;
  classPrefix?: string;
  labels?: MarkdownLabels;
  roles?: boolean;
  includePlainCopyButton?: boolean;
  includeMathSourceCopyButton?: boolean;
}

export declare function renderMarkdown(
  text: string,
  options?: RenderMarkdownOptions,
): Element | DocumentFragment;
