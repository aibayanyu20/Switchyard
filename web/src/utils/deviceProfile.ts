// v0.20: a 规则方案 on a device. No Vue / API imports (tests/deviceProfile.test.ts).

import type { OutboundRef, RuleProfile } from '../api/types.ts'

/** direct / block of an exit; everything else is "proxy" */
function kindOf(t: string): 'direct' | 'block' | 'proxy' {
  return t === 'direct' ? 'direct' : t === 'block' || t === 'drop' ? 'block' : 'proxy'
}

/** what the default exit does with everything no rule matched: 其他直连 / 其他拦截 / 其他走 X */
export function defaultExitText(def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  const kind = kindOf(def)
  return kind === 'direct' ? '其他直连' : kind === 'block' ? '其他拦截' : `其他走 ${labelOf(def)}`
}

/** 上网方式 of a device that uses a 规则方案: the profile decides, the default exit takes the rest */
export function profileRouteSentence(name: string, def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  return `按规则方案「${name}」分流，${defaultExitText(def, labelOf)}`
}

/**
 * What differs on this device from the subscription, '' when nothing does:
 * 节点选择 / 自动选择 mean the device's default exit, and the profile's 兜底 is not used.
 */
export function profileDeviceHint(p: Pick<RuleProfile, 'rules' | 'finalTarget'>, def: OutboundRef, labelOf: (r: OutboundRef) => string): string {
  const kind = kindOf(def)
  const name = { direct: '直连', block: '拦截', proxy: labelOf(def) }[kind]
  const parts: string[] = []
  const viaDefault = (p.rules ?? []).filter(r => r.enabled && (r.target === 'proxy' || r.target === 'auto')).length
  if (viaDefault && kind !== 'proxy')
    parts.push(`这台设备的默认出口是${name}，方案里 ${viaDefault} 条走「节点选择 / 自动选择」的规则在这里也会${name}`)
  if (kindOf(p.finalTarget || 'proxy') !== kind)
    parts.push(`方案的兜底只对订阅生效，这台设备没命中规则的流量走默认出口（${name}）`)
  return parts.length ? `${parts.join('；')}。需要的话到「上网方式」改默认出口` : ''
}
