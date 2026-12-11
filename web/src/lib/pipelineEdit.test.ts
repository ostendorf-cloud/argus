import { describe, expect, it } from 'vitest'
import {
  canMove,
  freeStepId,
  newOwnStep,
  orderOk,
  ownInsertIndex,
  problemsByField,
  removable,
  switchKind,
  templateSteps,
  toEdit,
  toForm,
} from './pipelineEdit'

const kinds = (steps: { kind: string }[]): string[] => steps.map((s) => s.kind)

describe('the steps of a new pipeline', () => {
  it('holds the fixed steps of the kind and nothing else', () => {
    expect(kinds(templateSteps('development'))).toEqual(['implement', 'precheck', 'review', 'merge'])
    expect(kinds(templateSteps('refinement'))).toEqual(['plan'])
  })

  it('lets the form remove only an own step and the rework step', () => {
    expect(removable('development', { id: 'a', kind: 'session' })).toBe(true)
    expect(removable('development', { id: 'a', kind: 'rework' })).toBe(true)
    for (const kind of ['implement', 'precheck', 'review', 'merge']) expect(removable('development', { id: kind, kind })).toBe(false)
    expect(removable('refinement', { id: 'plan', kind: 'plan' })).toBe(false)
  })
})

describe('the order of the steps', () => {
  const dev = (): ReturnType<typeof templateSteps> => templateSteps('development')

  it('refuses to move a fixed step past another fixed step', () => {
    const steps = dev()
    expect(canMove('development', steps, 1, -1)).toBe(false)
    expect(canMove('development', steps, 0, 1)).toBe(false)
    expect(canMove('development', steps, 0, -1)).toBe(false)
    expect(canMove('development', steps, 3, 1)).toBe(false)
  })

  it('keeps the merge step last and an own step between implement and merge', () => {
    const steps = dev()
    steps.splice(ownInsertIndex('development', steps), 0, newOwnStep(steps))
    expect(kinds(steps)).toEqual(['implement', 'precheck', 'review', 'session', 'merge'])
    expect(canMove('development', steps, 3, 1)).toBe(false)
    expect(canMove('development', steps, 3, -1)).toBe(true)
    expect(orderOk('development', steps)).toBe(true)
  })

  it('refuses an own step that writes after the pre-checks', () => {
    const steps = dev()
    const own = { ...newOwnStep(steps), access: 'write' }
    steps.splice(ownInsertIndex('development', steps), 0, own)
    expect(orderOk('development', steps)).toBe(false)
    steps.splice(3, 1)
    steps.splice(1, 0, own)
    expect(orderOk('development', steps)).toBe(true)
    expect(canMove('development', steps, 1, 1)).toBe(false)
  })

  it('keeps the rework step between implement and merge', () => {
    const steps = dev()
    steps.splice(3, 0, { ...newOwnStep(steps), kind: 'rework' })
    expect(orderOk('development', steps)).toBe(true)
    expect(canMove('development', steps, 3, 1)).toBe(false)
    expect(canMove('development', steps, 3, -1)).toBe(true)
  })

  it('puts an own step of a refinement pipeline after the plan step and lets it only read', () => {
    const steps = templateSteps('refinement')
    steps.push(newOwnStep(steps), newOwnStep(steps))
    expect(canMove('refinement', steps, 1, -1)).toBe(false)
    expect(canMove('refinement', steps, 1, 1)).toBe(true)
    expect(orderOk('refinement', [{ ...newOwnStep(steps), access: 'write' }])).toBe(false)
  })
})

describe('the kind of a pipeline', () => {
  it('keeps the own steps when the kind changes and makes them read only in a refinement pipeline', () => {
    const steps = templateSteps('development')
    steps.splice(3, 0, { ...newOwnStep(steps), access: 'write' })
    const refinement = switchKind('refinement', steps)
    expect(kinds(refinement)).toEqual(['plan', 'session'])
    expect(refinement[1]?.access).toBe('read')
    expect(kinds(switchKind('development', refinement))).toEqual(['implement', 'precheck', 'review', 'session', 'merge'])
  })
})

describe('the request of the editor', () => {
  it('leaves out the keys of the list and the empty values', () => {
    const form = toForm({
      name: 'docs',
      kind: 'development',
      description: 'Docs.',
      steps: [{ id: 'write', kind: 'implement', provider: 'claude', model: '', effort: 'low', instructions: '' }],
    })
    const edit = toEdit(form, 'abc')
    expect(edit.base).toBe('abc')
    expect(edit.steps).toEqual([{ id: 'write', kind: 'implement', provider: 'claude', effort: 'low' }])
    expect(JSON.stringify(edit)).not.toContain('key')
  })
})

describe('helpers', () => {
  it('finds a free step id', () => {
    expect(freeStepId([{ id: 'check', kind: 'session' }], 'check')).toBe('check-2')
    expect(freeStepId([], 'check')).toBe('check')
  })

  it('groups the problems by field', () => {
    const map = problemsByField([
      { field: 'name', message: 'a' },
      { field: 'name', message: 'b' },
      { field: '', message: 'c' },
    ])
    expect(map.get('name')).toEqual(['a', 'b'])
    expect(map.get('')).toEqual(['c'])
    expect(problemsByField(null).size).toBe(0)
  })
})
