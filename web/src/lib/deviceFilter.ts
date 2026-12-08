import type { Device } from '../api/types'

type QueryValue = string | null | (string | null)[] | undefined

/** Reads the switch "show revoked devices" from a route query. Anything but 1 counts as off. */
export function parseShowRevoked(query: Record<string, QueryValue>): boolean {
  const value = query.revoked
  const first = Array.isArray(value) ? value[0] : value
  return first === '1'
}

/** The route query of the switch. The default, off, is left out to keep the link short. */
export function toRevokedQuery(show: boolean): Record<string, string> {
  return show ? { revoked: '1' } : {}
}

export interface DeviceGroups {
  active: Device[]
  revoked: Device[]
}

/** Splits the list in the devices that work and the revoked ones. The order stays. */
export function groupDevices(devices: readonly Device[]): DeviceGroups {
  return {
    active: devices.filter((device) => !device.revoked),
    revoked: devices.filter((device) => device.revoked),
  }
}
