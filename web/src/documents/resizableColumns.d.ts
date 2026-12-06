export function resizableColumnsDirective(
  table: HTMLTableElement,
  directive: { expression: string },
  lifecycle: {
    evaluate: (expression: string) => string
    cleanup: (callback: () => void) => void
  },
): void
