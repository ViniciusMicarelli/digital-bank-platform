/** Where to send a person after login: the page that asked for the session, kept in ?voltar= (survives a reload). */
const LOGIN = '/entrar'

// Control characters (tab, CR, LF, NUL, DEL...): browsers drop some of them while parsing a URL, so "/\t/evil.com" becomes "//evil.com".
const hasControl = (text: string) => [...text].some((ch) => ch.charCodeAt(0) < 0x20 || ch.charCodeAt(0) === 0x7f)

/** Only same-site paths; never another origin, a protocol-relative link, control characters or the auth pages themselves. */
export function safeReturnPath(raw: string | null | undefined): string | null {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.includes('\\') || hasControl(raw)) return null
  if (/^\/(entrar|criar-conta)(\/|\?|#|$)/.test(raw)) return null
  return raw
}

/** The login URL that remembers `from` (path, search and hash of the page that lost its session). */
export function loginPath(from: { pathname: string; search?: string; hash?: string }): string {
  const back = safeReturnPath(`${from.pathname}${from.search ?? ''}${from.hash ?? ''}`)
  return back && back !== '/' ? `${LOGIN}?voltar=${encodeURIComponent(back)}` : LOGIN
}

/** The path to open after login: ?voltar= when it is safe, else the home page. */
export function pathAfterLogin(search: string): string {
  return safeReturnPath(new URLSearchParams(search).get('voltar')) ?? '/'
}
