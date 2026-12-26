import { renderToStaticMarkup } from 'react-dom/server'
import { Amount, Field, MoneyField, Muted, Notice } from './ui'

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

describe('mobile UI validation and formatting components', () => {
  it('renders Field with hint when valid and error message when invalid', () => {
    const withHint = renderToStaticMarkup(<Field label="Valor" hint="Digite em reais" />)
    expect(withHint).toContain('Valor')
    expect(withHint).toContain('Digite em reais')

    const withError = renderToStaticMarkup(<Field label="Valor" hint="Digite em reais" error="Campo obrigatório" />)
    expect(withError).toContain('Campo obrigatório')
    expect(withError).not.toContain('Digite em reais')
  })

  it('renders MoneyField with label and placeholder', () => {
    const html = renderToStaticMarkup(<MoneyField label="Quanto enviar" hint="Mínimo R$ 0,01" onValue={() => {}} />)
    expect(html).toContain('Quanto enviar')
    expect(html).toContain('0,00')
    expect(html).toContain('Mínimo R$ 0,01')
  })

  it('renders Notice only when a message exists', () => {
    expect(renderToStaticMarkup(<Notice>{''}</Notice>)).toBe('')
    const err = renderToStaticMarkup(<Notice tone="red">Falha ao carregar dados</Notice>)
    expect(err).toContain('Falha ao carregar dados')
  })

  it('renders Amount with credit/debit prefix and Muted text', () => {
    expect(renderToStaticMarkup(<Amount value={{ amount: '50.00', currency: 'BRL' }} direction="CREDIT" />)).toContain('+ R$ 50,00')
    expect(renderToStaticMarkup(<Amount value={{ amount: '12.30', currency: 'BRL' }} direction="DEBIT" />)).toContain('− R$ 12,30')
    expect(renderToStaticMarkup(<Muted>Nenhum registro encontrado.</Muted>)).toContain('Nenhum registro encontrado.')
  })
})
