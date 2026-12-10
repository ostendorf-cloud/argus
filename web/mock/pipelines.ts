// The pipelines of the mock. With an active version of the configuration repository the list
// shows one defined pipeline next to the others. Without one it shows the built-in pipelines,
// like the server does.

import type { Pipeline, PipelineList } from '../src/api/types'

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

export function mockPipelineList(settings: StepSetting[], repository: string, activeCommit: string): PipelineList {
  const active = activeCommit !== ''
  return {
    pipelines: active ? defined(settings) : builtIn(settings),
    built_in: !active,
    config_repository: repository,
    commit: activeCommit,
    engine: 'builtin',
  }
}
