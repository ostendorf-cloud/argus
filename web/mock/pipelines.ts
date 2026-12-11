// The pipelines of the mock. With an active version of the configuration repository the list
// shows one defined pipeline next to the others. Without one it shows the built-in pipelines,
// like the server does.

import type { Pipeline, PipelineEdit, PipelineList, PipelineProblem } from '../src/api/types'

interface StepSetting {
  step: string
  model: string
  effort: string
}

function builtIn(settings: StepSetting[]): Pipeline[] {
  const of = (step: string): { provider: string; model: string; effort: string } => {
    const found = settings.find((entry) => entry.step === step)
    return { provider: 'claude', model: found?.model ?? '', effort: found?.effort ?? '' }
  }
  return [
    {
      name: 'default',
      kind: 'development',
      built_in: true,
      description: 'Turns one planned slice into a merged pull request. Use it for every slice.',
      steps: [
        { id: 'implement', kind: 'implement', ...of('implement') },
        { id: 'precheck', kind: 'precheck' },
        { id: 'review', kind: 'review', ...of('review') },
        { id: 'rework', kind: 'rework', ...of('rework') },
        { id: 'merge', kind: 'merge' },
      ],
    },
    {
      name: 'refinement',
      kind: 'refinement',
      built_in: true,
      description: 'Turns an idea into a plan and ready slices. The owner approves the plan.',
      steps: [{ id: 'plan', kind: 'plan', ...of('plan') }],
    },
  ]
}

const defined = (settings: StepSetting[]): Pipeline[] => [
  {
    ...builtIn(settings)[0]!,
    built_in: false,
    path: 'pipeline/default.yaml',
  },
  {
    name: 'docs',
    kind: 'development',
    built_in: false,
    path: 'pipeline/docs.yaml',
    description: 'Use for slices that change documentation only. A cheaper model reviews them.',
    steps: [
      {
        id: 'write',
        kind: 'implement',
        provider: 'claude',
        model: 'claude-sonnet-5-5',
        effort: 'low',
        instructions: 'Change documentation files only.\n',
      },
      { id: 'precheck', kind: 'precheck' },
      { id: 'review', kind: 'review', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'medium' },
      {
        id: 'secrets',
        kind: 'session',
        provider: 'claude',
        model: 'claude-sonnet-5-5',
        effort: 'medium',
        brief: 'Look for secrets and tokens in the change.\nReport each one as a finding.\n',
        access: 'read',
        result: 'blocking',
      },
      { id: 'merge', kind: 'merge' },
    ],
  },
  builtIn(settings)[1]!,
].map((pipeline) => ({ ...pipeline, built_in: false, path: pipeline.path ?? `pipeline/${pipeline.name}.yaml` }))

// The editor. The server renders and validates a definition. The mock does the same in a
// smaller form: it checks the common rules and writes the file in the canonical layout.

const nameRE = /^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$/
const idRE = /^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$/
const modelRE = /^[A-Za-z0-9][A-Za-z0-9._[\]-]{0,63}$/
const required = ['implement', 'precheck', 'review', 'merge']

function scalar(value: string): string {
  return /^[A-Za-z0-9][^#:"'\\]*$/.test(value) && value === value.trim() ? value : JSON.stringify(value)
}

function field(name: string, value: string): string[] {
  if (!value.includes('\n')) return [`    ${name}: ${scalar(value)}`]
  const body = value.replace(/\n+$/, '')
  return [`    ${name}: ${value.endsWith('\n') ? '|' : '|-'}`, ...body.split('\n').map((line) => (line === '' ? '' : `      ${line}`))]
}

/** The canonical text of a definition. */
export function renderPipeline(edit: PipelineEdit): string {
  const lines = ['version: 1', `name: ${scalar(edit.name)}`, `description: ${scalar(edit.description)}`, `kind: ${scalar(edit.kind)}`, 'steps:']
  for (const step of edit.steps) {
    const own: string[] = [`id: ${scalar(step.id)}`, `kind: ${scalar(step.kind)}`]
    for (const key of ['model', 'effort'] as const) if (step[key]) own.push(`${key}: ${scalar(step[key] ?? '')}`)
    const body: string[] = []
    if (step.instructions) body.push(...field('instructions', step.instructions))
    if (step.brief) body.push(...field('brief', step.brief))
    if (step.access) body.push(`    access: ${scalar(step.access)}`)
    if (step.result) body.push(`    result: ${scalar(step.result)}`)
    lines.push(`  - ${own[0]}`, ...own.slice(1).map((line) => `    ${line}`), ...body)
  }
  return `${lines.join('\n')}\n`
}

/** The problems of a definition with their fields, a part of what the server finds. */
export function checkPipeline(edit: PipelineEdit): PipelineProblem[] {
  const out: PipelineProblem[] = []
  const add = (fieldName: string, message: string): number => out.push({ field: fieldName, message })
  if (!nameRE.test(edit.name)) add('name', 'name must be 1 to 40 characters of a-z, 0-9 and -, start with a letter and end with a letter or digit')
  if (edit.description.trim() === '') add('description', 'the description is required: one line that tells the plan step when to use this pipeline')
  if (edit.kind !== 'development' && edit.kind !== 'refinement') add('kind', 'the pipeline kind is not known, use refinement or development')
  const seen = new Set<string>()
  edit.steps.forEach((step, i) => {
    const at = `steps[${i}]`
    if (!idRE.test(step.id)) add(`${at}.id`, 'a step id must be 1 to 32 characters of a-z, 0-9 and -, start with a letter and end with a letter or digit')
    else if (seen.has(step.id)) add(`${at}.id`, `the step id ${step.id} is used twice`)
    seen.add(step.id)
    if (step.model && !modelRE.test(step.model)) add(`${at}.model`, 'the model name is not valid: use 1 to 64 letters, digits, - . _ [ ], starting with a letter or digit')
    if (step.effort && !['low', 'medium', 'high', 'xhigh', 'max'].includes(step.effort)) add(`${at}.effort`, `the effort ${step.effort} is not known`)
    if (step.kind === 'session') {
      if ((step.brief ?? '').trim() === '') add(`${at}.brief`, 'an own step needs a brief: the text the session starts from')
      if (step.access !== 'read' && step.access !== 'write') add(`${at}.access`, 'access must be read or write')
      if (step.result !== 'blocking' && step.result !== 'notes') add(`${at}.result`, 'result must be blocking or notes')
    }
  })
  if (edit.kind === 'development') {
    for (const kind of required) if (!edit.steps.some((s) => s.kind === kind)) add('', `a development pipeline needs a ${kind} step`)
  } else if (!edit.steps.some((s) => s.kind === 'plan')) add('', 'a refinement pipeline needs the step kind plan')
  return out
}

/** A short stand-in for the SHA-256 of a file. */
export function mockBase(text: string): string {
  let h = 5381
  for (const ch of text) h = (h * 33 + ch.charCodeAt(0)) >>> 0
  return `mock-${h.toString(16)}`
}

export function mockPipelineList(settings: StepSetting[], repository: string, activeCommit: string): PipelineList {
  const active = activeCommit !== ''
  return {
    pipelines: active ? defined(settings) : builtIn(settings),
    built_in: !active,
    config_repository: repository,
    commit: activeCommit,
  }
}
