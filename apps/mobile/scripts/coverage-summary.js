// Prints the jest coverage-summary.json as a markdown table (CI step summary).
const { total } = require('../coverage/coverage-summary.json')
const rows = Object.entries(total).map(([k, v]) => `| ${k} | ${v.covered}/${v.total} | ${v.pct}% |`)
console.log(['| metric | covered | % |', '|---|---|---|', ...rows].join('\n'))
