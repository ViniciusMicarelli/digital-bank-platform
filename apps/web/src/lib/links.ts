/** The public page that checks a receipt. The demo is a static site with hash routes. */
export const receiptLink = (code: string) =>
  import.meta.env.VITE_DEMO
    ? `${window.location.origin}${window.location.pathname}#/comprovante/${code}`
    : `${window.location.origin}/comprovante/${code}`
