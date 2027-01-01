import { renderToStaticMarkup } from 'react-dom/server'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { withMinDuration } from '../lib/actionTiming'
import { PayQR, Receive } from '../app/(tabs)/pix'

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
    ZoomIn: { duration: () => ({}), springify: () => ({ damping: () => ({}) }) },
    FadeInDown: { duration: () => ({ delay: () => ({}) }), delay: () => ({ duration: () => ({}) }) },
    useAnimatedStyle: () => ({}),
    useSharedValue: (v: unknown) => ({ get: () => v, set: () => {} }),
    withRepeat: (v: unknown) => v,
    withSequence: (v: unknown) => v,
    withSpring: (v: unknown) => v,
    withTiming: (v: unknown) => v,
  }
})

jest.mock('react-native-svg', () => {
  const React = jest.requireActual<typeof import('react')>('react')
  return { SvgXml: (props: Record<string, unknown>) => React.createElement('svg', props) }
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

describe('Mobile Pix QR Code screens', () => {
  it('renders Cobrar com QR Code form when customer has a Pix key', () => {
    mockUseQuery.mockReturnValue({
      isLoading: false,
      data: [{ id: 'k-1', type: 'EMAIL', value: 'bruno@example.com' }],
    })

    const html = renderToStaticMarkup(<Receive accountId="acc-1" />)
    expect(html).toContain('Cobrar com QR Code')
    expect(html).toContain('Valor (opcional)')
    expect(html).toContain('Descrição (opcional)')
    expect(html).toContain('Gerar QR Code')
  })

  it('renders Pagar Pix copia e cola form with paste field and Ler código action', () => {
    const html = renderToStaticMarkup(<PayQR accountId="acc-1" />)
    expect(html).toContain('Pagar Pix copia e cola')
    expect(html).toContain('Código')
    expect(html).toContain('Ler código')
  })

  it('withMinDuration enforces 1.5–2.5 s feedback window and propagates rejections', async () => {
    jest.useFakeTimers()
    const op = Promise.resolve('paid')
    let settled = false
    const pending = withMinDuration(op, 1800).then((v) => {
      settled = true
      return v
    })

    await Promise.resolve()
    expect(settled).toBe(false)

    await jest.advanceTimersByTimeAsync(1800)
    await expect(pending).resolves.toBe('paid')
    expect(settled).toBe(true)

    const failing = withMinDuration(Promise.reject(new Error('QR_CODE_UNAVAILABLE')), 1500)
    const rejectionAssertion = expect(failing).rejects.toThrow('QR_CODE_UNAVAILABLE')
    await jest.advanceTimersByTimeAsync(1500)
    await rejectionAssertion
    jest.useRealTimers()
  })
})
