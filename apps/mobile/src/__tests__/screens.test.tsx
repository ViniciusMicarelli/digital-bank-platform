import { renderToStaticMarkup } from 'react-dom/server'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import Notifications from '../app/notificacoes'
import ConsentsScreen from '../app/consentimentos'
import Spending from '../app/gastos'
import CloseAccount from '../app/encerrar-conta'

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

const mockUseQuery = useQuery as jest.Mock
const mockUseMutation = useMutation as jest.Mock
const mockUseQueryClient = useQueryClient as jest.Mock

beforeEach(() => {
  mockUseQuery.mockReset()
  mockUseMutation.mockReset()
  mockUseQueryClient.mockReset()
  mockUseQueryClient.mockReturnValue({ invalidateQueries: jest.fn() })
  mockUseMutation.mockReturnValue({ mutate: jest.fn(), isPending: false })
})

describe('mobile screens empty and error states', () => {
  it('renders Notifications empty state when there are no notifications', () => {
    mockUseQuery.mockImplementation(({ queryKey }: { queryKey: string[] }) => {
      if (queryKey[1] === 'list') {
        return { isLoading: false, data: { notifications: [], unread_count: 0 } }
      }
      return { isLoading: false, data: { push: true, email: false } }
    })

    const html = renderToStaticMarkup(<Notifications />)
    expect(html).toContain('Nenhuma notificação ainda.')
    expect(html).toContain('0 não lidas')
  })

  it('renders ConsentsScreen empty and error states', () => {
    mockUseQuery.mockImplementation(({ queryKey }: { queryKey: string[] }) => {
      if (queryKey[0] === 'consents') {
        return { isLoading: false, isError: false, data: [] }
      }
      return { isLoading: false, data: [] }
    })

    const emptyHtml = renderToStaticMarkup(<ConsentsScreen />)
    expect(emptyHtml).toContain('Nenhum consentimento encontrado')

    mockUseQuery.mockImplementation(({ queryKey }: { queryKey: string[] }) => {
      if (queryKey[0] === 'consents') {
        return { isLoading: false, isError: true, error: new Error('Falha de rede'), data: undefined }
      }
      return { isLoading: false, data: [] }
    })

    const errHtml = renderToStaticMarkup(<ConsentsScreen />)
    expect(errHtml).toContain('Não foi possível carregar os consentimentos.')
    expect(errHtml).toContain('Tentar de novo')
  })

  it('renders Spending empty budgets and empty summary states', () => {
    mockUseQuery.mockImplementation(({ queryKey }: { queryKey: string[] }) => {
      if (queryKey[0] === 'budgets') {
        return { isLoading: false, data: [] }
      }
      return {
        isLoading: false,
        data: {
          total: { amount: '0.00', currency: 'BRL' },
          previous_total: { amount: '0.00', currency: 'BRL' },
          categories: [],
          merchants: [],
        },
      }
    })

    const html = renderToStaticMarkup(<Spending />)
    expect(html).toContain('Defina quanto quer gastar por mês')
    expect(html).toContain('Nenhum gasto neste mês.')
    expect(html).toContain('Sem compras neste mês.')
  })

  it('renders CloseAccount happy path with will_cancel summary', () => {
    mockUseQuery.mockReturnValue({
      isLoading: false,
      isError: false,
      isFetching: false,
      refetch: jest.fn(),
      data: {
        account_id: 'acc-1',
        status: 'ACTIVE',
        can_close: true,
        blockers: [],
        will_cancel: { pix_schedules: 2, boleto_schedules: 1, pix_automatico: 0, empty_savings_boxes: 1 },
      },
    })

    const html = renderToStaticMarkup(<CloseAccount />)
    expect(html).toContain('Encerrar conta')
    expect(html).toContain('2 Pix agendados, 1 boleto agendado, 1 caixinha vazia')
    expect(html).toContain('Encerrar definitivamente')
  })

  it('renders CloseAccount blockers and error state', () => {
    mockUseQuery.mockReturnValue({
      isLoading: false,
      isError: false,
      isFetching: false,
      refetch: jest.fn(),
      data: {
        account_id: 'acc-1',
        status: 'ACTIVE',
        can_close: false,
        blockers: [
          { code: 'BALANCE', amount: { amount: '15.00', currency: 'BRL' } },
          { code: 'UNPAID_INVOICE', amount: { amount: '90.00', currency: 'BRL' } },
          { code: 'ACCOUNT_BLOCKED', reason: 'Bloqueio preventivo' },
        ],
        will_cancel: { pix_schedules: 0, boleto_schedules: 0, pix_automatico: 0, empty_savings_boxes: 0 },
      },
    })

    const blockersHtml = renderToStaticMarkup(<CloseAccount />)
    expect(blockersHtml).toContain('Antes de encerrar, resolva')
    expect(blockersHtml).toContain('15,00')
    expect(blockersHtml).toContain('90,00')
    expect(blockersHtml).toContain('A conta está bloqueada')
    expect(blockersHtml).toContain('Bloqueio preventivo')

    mockUseQuery.mockReturnValue({
      isLoading: false,
      isError: true,
      isFetching: false,
      error: new Error('Falha de rede'),
      refetch: jest.fn(),
      data: undefined,
    })

    const errHtml = renderToStaticMarkup(<CloseAccount />)
    expect(errHtml).toContain('Sem conexão com o servidor.')
    expect(errHtml).toContain('Tentar de novo')
  })
})
