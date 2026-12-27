import { act, cleanup, render } from '@testing-library/react'
import { useEffect, useState } from 'react'
import { afterEach, describe, expect, it } from 'vitest'
import { useCountUp } from './motion'

const brl = (n: number) => n.toFixed(2).replace('.', ',')

let setTarget: (n: number) => void = () => {}
let setShown: (b: boolean) => void = () => {}

function Probe({ start }: { start: number }) {
  const [target, setT] = useState(start)
  const [shown, setS] = useState(true)
  useEffect(() => { setTarget = setT; setShown = setS }, [setT, setS])
  const ref = useCountUp(target, brl)
  return <p data-testid="p">{shown ? <span ref={ref}>{brl(target)}</span> : 'oculto'}</p>
}

const text = () => document.querySelector('[data-testid="p"]')!.textContent

function mockMotion(reduce: boolean) {
  window.matchMedia = ((q: string) => ({ matches: reduce && q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, onchange: null, dispatchEvent: () => false })) as typeof window.matchMedia
}

afterEach(cleanup)
const sleep = (ms: number) => act(async () => { await new Promise((r) => setTimeout(r, ms)) })

describe('useCountUp always ends on the exact target', () => {
  it('settles on the target after the animation', async () => {
    mockMotion(false)
    render(<Probe start={0} />)
    act(() => setTarget(200))
    await sleep(1700)
    expect(text()).toBe('200,00')
  })

  it('target changing mid-animation ends on the latest target', async () => {
    mockMotion(false)
    render(<Probe start={0} />)
    act(() => setTarget(12.08))
    await sleep(400)
    act(() => setTarget(200))
    await sleep(1700)
    expect(text()).toBe('200,00')
  })

  it('target changing right as the earlier tween would finish still ends on the latest', async () => {
    mockMotion(false)
    render(<Probe start={0} />)
    act(() => setTarget(12.08))
    await sleep(1090)
    act(() => setTarget(200))
    await sleep(20)
    await sleep(1700)
    expect(text()).toBe('200,00')
  })

  it('hiding and showing the value mid-animation never leaves a stale number', async () => {
    mockMotion(false)
    render(<Probe start={0} />)
    act(() => setTarget(12.08))
    await sleep(300)
    act(() => setShown(false))
    act(() => setTarget(200))
    act(() => setShown(true))
    await sleep(1700)
    expect(text()).toBe('200,00')
  })

  it('reduced motion shows the target immediately and after every change', () => {
    mockMotion(true)
    render(<Probe start={0} />)
    act(() => setTarget(12.08))
    expect(text()).toBe('12,08')
    act(() => setTarget(200))
    expect(text()).toBe('200,00')
  })
})
