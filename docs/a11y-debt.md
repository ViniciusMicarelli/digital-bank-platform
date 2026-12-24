# Dívida de acessibilidade (axe)

Os testes `apps/web/e2e-demo/a11y-tabs.spec.ts` rodam o axe (wcag2a, wcag2aa, wcag21a, wcag21aa, best-practice) com **todas as regras ligadas**
em Extrato e Caixinhas. Duas regras têm itens conhecidos fora do escopo das abas; eles ficam de fora **por seletor**, nunca por regra desligada.
Qualquer violação nova, fora destes seletores, derruba o teste. A lista executável está em `apps/web/e2e-demo/a11y-debt.ts`: mude os dois juntos.

As próprias abas (`[role="tablist"]`) têm contraste checado à parte e não podem entrar na lista.

## `color-contrast`

Texto abaixo de 4,5:1 sobre o fundo, na paleta atual (`src/index.css`).

| Seletor | O que é | Onde aparece |
| --- | --- | --- |
| `.text-muted` | texto secundário (`--muted`) | linhas do Extrato (tipo e data), subtítulos, rótulos de campos, textos de Caixinhas |
| `.text-positive` | valores de entrada (`--positive`) | Extrato, saldos e valores de Caixinhas |
| `.text-brand-strong` | links e ícones de destaque (`--brand-strong`) | "Informe de rendimentos", botões de Caixinhas |
| `.bg-brand-soft` | ícone sobre fundo verde claro | cabeçalho de Caixinhas |
| `.capitalize.bg-surface` | cabeçalho de data de cada grupo do Extrato | Extrato |
| `[data-layout-main] ~ p` | linha "Atualizações em tempo real" sob o `<main>` | todas as telas, só em telas largas |

Correção sugerida: escurecer `--muted`, `--positive` e `--brand-strong` no tema claro até 4,5:1 sobre `--surface` e `--surface-2`, e rever o fundo de `--brand-soft`.
É uma decisão de design (muda a aparência do app inteiro), por isso não entrou no PR de abas.

Já corrigido no PR: as abas inativas usavam `text-muted` sobre `--surface-2` (abaixo de 4,5:1) e agora usam `text-fg-2`.

## `region`

Conteúdo fora de um marco (landmark) da página.

| Seletor | O que é |
| --- | --- |
| `[data-demo-banner]` | faixa "Demonstração: dados fictícios" (só no build demo; `role="note"` não é marco) |
| `[data-layout-main] ~ p` | linha "Atualizações em tempo real" sob o `<main>` |

Correção sugerida: colocar o banner dentro de um `<header>`/`role="region"` com nome e a linha de tempo real dentro de `<footer>`.

## Já corrigido neste PR

- `label-content-name-mismatch`: o botão de cada linha do Extrato tinha `aria-label="Comprovante: …"`, que não continha o texto visível. Agora o nome começa pelo texto visível (nome, tipo, data e valor) e termina com "Abrir comprovante" (`FeedRow`, com teste em `FeedRow.test.tsx`).
