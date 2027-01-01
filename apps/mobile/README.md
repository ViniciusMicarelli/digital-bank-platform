# Mobile app

The Digital Bank on iOS and Android: onboarding with KYC, home with balance and statement (pull to refresh), Pix (send with key lookup, keys, QR Code request and share, copia e cola), cards (password sheet to reveal the number, controls, simulated purchases), boletos, credit and invoices, notifications that arrive live as a banner, and preferences.

Expo SDK 58 · React Native · Expo Router · Reanimated · TanStack Query · `@bank/core` (shared with the web app, from [`packages/ts-core`](../../packages/ts-core)).

## Design

The same semantic tokens as the web app (jade for the bank and money in, neutral for money out, red only for failures, amber for pending, violet for credit), with light and dark values in [`src/lib/theme.tsx`](src/lib/theme.tsx). The theme follows the system, or Sistema / Claro / Escuro in Mais › Aparência (saved on the device). Inter via `@expo-google-fonts/inter`, Lucide icons.

Surfaces are solid with a hairline border ([`Glass.tsx`](src/components/Glass.tsx)) over a plain background: a blur per card made scrolling and taps lag on phones. The floating tab bar uses **Apple's Liquid Glass** (`expo-glass-effect`) on iOS 26, where it is native; buttons are pills, inputs are filled iOS fields, the home has the round shortcut carousel, my cards and the credit invoice.

GSAP needs a DOM, so the app animates with **Reanimated** (the React Native standard): cards enter in a cascade, buttons spring when pressed, the segmented control's indicator slides, the card flips to its back after step-up, notification banners slide in, balances count up, skeletons pulse while loading, and the sign-in cards float. Reanimated honors the system's reduced-motion setting.

## Run on a phone

```bash
make up        # the backend (repo root)
make mobile    # starts Expo; scan the QR code with Expo Go
```

The phone must reach the computer running Expo (same network). In development the Expo dev server forwards the API (`/v1/*`, streams included) to the gateway on port 8000 (`metro.config.js`, `API_PROXY_TARGET` to change it), so the app calls the same address it was loaded from; set `EXPO_PUBLIC_API_URL` to call a gateway directly. Everything it uses ships in Expo Go, so no native build is needed for development; store builds go through EAS (`npx eas-cli build`). `ios/` and `android/` are generated (`npx expo prebuild`) and not committed.

## Notes

| Concern | Choice |
|---|---|
| Session | Refresh token in the Keychain / Keystore (`expo-secure-store`, `WHEN_UNLOCKED_THIS_DEVICE_ONLY`), restored before the first screen; access token in memory. |
| Navigation | `Stack.Protected` keeps signed-out and signed-in screens apart; the tab layout sends customers without a verified identity or an account to onboarding. |
| Live notifications | React Native's `fetch` does not stream, so the SSE transport is an incremental `XMLHttpRequest` (`xhrTransport` in `@bank/core`); the web build uses fetch streaming. |
| Idempotency | Every money-moving request carries an `Idempotency-Key` (`crypto.randomUUID` from `expo-crypto`), kept while the same form is retried. |
| Sandbox | Test-only helpers (receive a Pix from another bank, pass the card, close an invoice, approve a KYC review) sit in dashed "Ambiente de testes" boxes. |

## Dependency overrides

`package.json` pins `minimatch` to `^11.0.10` for `@expo/fingerprint` (through `expo`) and `@typescript-eslint/typescript-estree`, because the versions they resolved on their own (10.2.6 and 11.0.9) are affected by GHSA-g3hv-75wg-m249, GHSA-c859-jr93-m5j4 and GHSA-3924-r96c-gp9w. The 3.1.5 copies used by eslint and `serve-handler` are outside the affected range and are left alone.

Remove the overrides once `expo` and `@typescript-eslint/typescript-estree` ask for `minimatch` `>=11.0.10` by themselves. Check with `npm ls minimatch` (no copy below 11.0.10 among those two) and `npm audit` (0 vulnerabilities) after removing them and running `npm install`.

## Test

```bash
make mobile-test   # unit tests, lint, typecheck, expo-doctor
make mobile-e2e    # web build + Playwright at a phone viewport against the stack
```

Screen tests live in `src/__tests__/`, outside `src/app/`: Expo Router treats
files under `src/app/` as routes, including test files. The route structure unit
test prevents test files from being shipped as screens. See the
[Expo Router directory rules](https://docs.expo.dev/router/basics/core-concepts/).

SDK compatibility is checked with `npx expo install --check` and
`npx expo-doctor`. Use `npx expo install --fix` only when these report an
incompatible dependency; do not copy an older branch's lockfile over this one.

## Boleto scheduling

For fixed-amount boletos, enter the payment date as `DD/MM/AAAA`, then review
recipient, amount and date before confirming. Today pays immediately; a future
date schedules the payment without reserving funds. Dates use Brasília, are
limited to one year and the effective due date (weekend due dates move to
Monday), matching payment-service. Overdue fixed-amount boletos can still be
paid today with the lookup's quoted charges. Boletos without a fixed amount
remain a web-only flow; mobile explains this before sending a payment.

The history shows scheduled dates, processing states and refusal reasons.
Scheduled payments have a separate cancellation confirmation; failures keep
that confirmation available for retry. History refreshes every 30 seconds and
can be refreshed manually. A failed history request is shown as an error rather
than an empty list. Payment retries keep the same idempotency key for the same
account, canonical line and date; a changed submission gets a new key.

```bash
npm run test:coverage -- --ci --runInBand  # helpers and existing unit suites
npm run export:web
npm run e2e:mock                          # real web export with HTTP fixtures
```

The fixture suite runs independently of Docker, on port 8083, and covers review,
immediate payment, scheduling, date validation, retries, cancellation and history
recovery. CI runs it after exporting the mobile app. It does not replace
`make mobile-e2e`, which exercises the real gateway and bank stack, or testing
on an iOS/Android device.

## Push notifications

`expo-notifications`, no Expo/Apple/Firebase account in the code: the app asks the OS for the native device token (`getDevicePushTokenAsync`) and registers it with `POST /v1/push/devices`. The permission is requested only from **Mais → Notificações push**; on sign-in the phone is re-registered silently when the permission was already granted. Sign-out revokes the registration first (`DELETE /v1/push/devices/{id}`), then ends the session. The app stores only the device id the API returned (Keychain/Keystore), never the token. Pushes carry `digitalbank://notifications/<id>`; tapping one opens the notifications screen. Real delivery needs a development build and APNs/FCM credentials (not part of this change).
