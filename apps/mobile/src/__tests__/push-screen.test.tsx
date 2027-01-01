import { renderToStaticMarkup } from 'react-dom/server'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import PushPreferences from '../app/notificacoes-push'

jest.mock('@tanstack/react-query', () => ({
  useQuery: jest.fn(),
  useMutation: jest.fn(),
  useQueryClient: jest.fn(),
}))

jest.mock('lucide-react-native', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  const Icon = (props: Record<string, unknown>) => React.createElement('svg', props)
  return new Proxy({}, { get: () => Icon })
})

jest.mock('react-native-reanimated', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  const View = (props: Record<string, unknown>) => React.createElement('div', props)
  return {
    __esModule: true,
    default: { View, createAnimatedComponent: (c: unknown) => c },
    FadeInDown: { duration: () => ({ delay: () => ({}) }), delay: () => ({ duration: () => ({}) }) },
    useAnimatedStyle: () => ({}),
    useSharedValue: (v: unknown) => ({ get: () => v, set: () => {} }),
    withRepeat: (v: unknown) => v,
    withSequence: (v: unknown) => v,
    withSpring: (v: unknown) => v,
    withTiming: (v: unknown) => v,
  }
})

jest.mock('react-native-safe-area-context', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  return {
    SafeAreaView: (props: Record<string, unknown>) => React.createElement('div', props),
  }
})

jest.mock('expo-blur', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  return {
    BlurView: (props: Record<string, unknown>) => React.createElement('div', props),
  }
})

jest.mock('expo-linear-gradient', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  return {
    LinearGradient: (props: Record<string, unknown>) => React.createElement('div', props),
  }
})

jest.mock('../components/StepUp', () => ({
  useStepUp: () => ({ confirm: jest.fn(), modal: null }),
}))

jest.mock('../lib/queries', () => {
  const actual = jest.requireActual('../lib/queries')
  return {
    ...actual,
    useAccount: () => ({ id: 'acc-1', branch: '0001', number: '12345-6', status: 'ACTIVE' }),
    useAccounts: () => ({ data: [{ id: 'acc-1', branch: '0001', number: '12345-6', status: 'ACTIVE' }] }),
  }
})

jest.mock('expo-notifications', () => ({}))
jest.mock('../lib/push', () => ({ enablePush: jest.fn(), fetchPushPrefs: jest.fn(), savePushPrefs: jest.fn(), pushPermission: jest.fn() }))

const mockUseQuery = useQuery as jest.Mock
const mockUseMutation = useMutation as jest.Mock

beforeEach(() => {
  mockUseQuery.mockReset()
  mockUseMutation.mockReset()
  ;(useQueryClient as jest.Mock).mockReturnValue({ setQueryData: jest.fn() })
})

const mutation = (over: Record<string, unknown> = {}) => ({ mutate: jest.fn(), isPending: false, isError: false, data: undefined, ...over })

describe('push preferences screen', () => {
  it('lists the three categories', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: false, data: { transactions: true, security: true, billing: false } })
    mockUseMutation.mockReturnValue(mutation())
    const html = renderToStaticMarkup(<PushPreferences />)
    for (const label of ['Transações', 'Segurança', 'Cobranças']) expect(html).toContain(label)
  })

  it('shows security on and disabled as "Sempre ativa", whatever the API says', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: false, data: { transactions: true, security: false, billing: true } })
    mockUseMutation.mockReturnValue(mutation())
    const html = renderToStaticMarkup(<PushPreferences />)
    expect(html).toContain('Sempre ativa')
    const security = html.slice(html.indexOf('Segurança'), html.indexOf('Cobranças'))
    expect(security).toContain('value="true"')
    expect(security).toContain('disabled=""')
  })

  it('disables the toggles while a save is in flight', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: false, data: { transactions: true, security: true, billing: true } })
    mockUseMutation.mockReturnValue(mutation({ isPending: true }))
    const html = renderToStaticMarkup(<PushPreferences />)
    expect(html.match(/disabled=""/g)?.length).toBe(3)
  })

  it('explains a denied permission', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: false, data: { transactions: true, security: true, billing: true } })
    mockUseMutation.mockReturnValue(mutation({ data: { status: 'denied' } }))
    expect(renderToStaticMarkup(<PushPreferences />)).toContain('Permissão negada')
  })

  it('shows a registration error', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: false, data: { transactions: true, security: true, billing: true } })
    mockUseMutation.mockReturnValue(mutation({ data: { status: 'error', message: 'Muitos dispositivos' } }))
    expect(renderToStaticMarkup(<PushPreferences />)).toContain('Muitos dispositivos')
  })

  it('shows a preferences load error', () => {
    mockUseQuery.mockReturnValue({ isLoading: false, isError: true, data: undefined })
    mockUseMutation.mockReturnValue(mutation())
    expect(renderToStaticMarkup(<PushPreferences />)).toContain('Não foi possível carregar suas preferências')
  })
})
