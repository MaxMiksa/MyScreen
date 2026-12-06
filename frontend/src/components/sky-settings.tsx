import { ArrowLeft, Sparkles, CloudSun } from 'lucide-react'
import { useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Select } from '@/components/ui/select'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Slider } from '@/components/ui/slider'
import { Switch } from '@/components/ui/switch'
import { useI18n } from '@/lib/i18n-context'
import { cloudLayouts, skyScenes } from '@/lib/sky-preference'
import type { SkyPreferences, SkySettings } from '@/lib/sky-preference'
import type { StageKey } from '@/components/scene-panel'
import type { TextKey } from '@/lib/i18n'

const names = { morning: '早晨', midday: '中午', dusk: '傍晚', night: '夜晚' } as const

export function SkySettingsEditor({ scene, selectScene, value, change, slide, finishSlide, back, seedsAvailable }: {
  scene: StageKey; selectScene: (scene: StageKey) => void; value: SkyPreferences
  change: (update: (value: SkySettings) => void) => void; back: () => void
  slide: (update: (value: SkySettings) => SkySettings) => void; finishSlide: () => void
  seedsAvailable: boolean
}) {
  const { t } = useI18n()
  const sky = value[scene]
  return <div className="sky-settings">
    <div className="sky-settings-top">
      <Button variant="ghost" size="icon" aria-label={t('返回通用')} title={t('返回通用')} onClick={back}><ArrowLeft /></Button>
      <SegmentedControl
        className="sky-scene-selector"
        value={scene}
        onValueChange={selectScene}
        label={t('预览场景')}
        options={skyScenes.map(key => ({ value: key, label: t(names[key]) }))}
      />
    </div>
    <div className="sky-settings-columns">
      <section className="sky-effect-card" aria-label={t('星星')}>
        <div className="sky-effect-heading"><h2><Sparkles />{t('星星')}</h2><Switch aria-label={t('显示星星')} checked={sky.stars.enabled} onCheckedChange={on => change(s => { s.stars.enabled = on })} /></div>
        <Select aria-label={t('星空样式')} value={sky.stars.style} onValueChange={v => change(s => { s.stars.style = v === 'dense' ? 'dense' : 'sparse' })} options={[{ value: 'sparse', label: t('稀疏清晰') }, { value: 'dense', label: t('满天繁星') }]} />
        <SkySlider label="数量" aria="星星数量" value={sky.stars.count} change={count => slide(s => s.stars.count === count ? s : { ...s, stars: { ...s.stars, count } })} finish={finishSlide} />
        <SkySlider label="亮度" aria="星星亮度" value={sky.stars.brightness} change={brightness => slide(s => s.stars.brightness === brightness ? s : { ...s, stars: { ...s.stars, brightness } })} finish={finishSlide} />
        <SkySlider label="闪烁" aria="星星闪烁" value={sky.stars.twinkle} change={twinkle => slide(s => s.stars.twinkle === twinkle ? s : { ...s, stars: { ...s.stars, twinkle } })} finish={finishSlide} />
      </section>
      <section className="sky-effect-card" aria-label={t('云彩')}>
        <div className="sky-effect-heading"><h2><CloudSun />{t('云彩')}</h2><Switch aria-label={t('显示云彩')} checked={sky.clouds.enabled} onCheckedChange={on => change(s => { s.clouds.enabled = on })} /></div>
        <Select aria-label={t('云彩样式')} value={sky.clouds.style} onValueChange={v => change(s => { s.clouds.style = v === 'legacy' || v === 'puffs' || v === 'layers' ? v : 'wisps' })} options={[{ value: 'legacy', label: '旧版薄云 · 增强' }, { value: 'wisps', label: t('轻薄流云') }, { value: 'puffs', label: t('蓬松云团') }, { value: 'layers', label: t('层叠云海') }]} />
        {sky.clouds.style !== 'legacy' && <Select aria-label={t('云彩分布')} value={sky.clouds.layout} onValueChange={v => change(s => { s.clouds.layout = cloudLayouts.find(layout => layout === v) ?? 'original' })} options={cloudLayouts.map((layout, index) => ({ value: layout, label: t((['原有分布', '自然散布', '错落高低', '弧形环绕', '远近云层'] as const)[index]) }))} />}
        <Select aria-label={t('云彩移动方式')} value={sky.clouds.motion} onValueChange={v => change(s => { s.clouds.motion = v === 'float' ? 'float' : 'drift' })} options={[{ value: 'drift', label: t('随风飘动') }, { value: 'float', label: t('原地轻浮') }]} />
        <SkySlider label="浓度" aria="云彩浓度" value={sky.clouds.density} change={density => slide(s => s.clouds.density === density ? s : { ...s, clouds: { ...s.clouds, density } })} finish={finishSlide} />
        <SkySlider label="速度" aria="云彩速度" value={sky.clouds.speed} change={speed => slide(s => s.clouds.speed === speed ? s : { ...s, clouds: { ...s.clouds, speed } })} finish={finishSlide} />
      </section>
    </div>
    {seedsAvailable && <div className="form-row"><label htmlFor="seed-motion">{t('蒲公英动效')}</label><Select id="seed-motion" value={sky.seeds.motion} onValueChange={v => change(s => { s.seeds.motion = v === 'wind' ? 'wind' : 'float' })} options={[{ value: 'float', label: t('原有轻漂') }, { value: 'wind', label: t('随风漂浮') }]} /></div>}
  </div>
}

function SkySlider({ label, aria, value, change, finish }: { label: TextKey; aria: TextKey; value: number; change: (value: number) => void; finish: () => void }) {
  const { t } = useI18n()
  const dragging = useRef(false)
  const [local, setLocal] = useState<number | null>(null)
  const shown = local ?? value
  const end = () => { dragging.current = false; finish(); setLocal(null) }
  return <div className="sky-effect-slider"><span>{t(label)}</span><Slider aria-label={t(aria)} aria-valuetext={`${shown}%`} min={0} max={100} step={1} value={[shown]}
    onPointerDown={() => { dragging.current = true }}
    onPointerUp={end} onPointerCancel={end} onLostPointerCapture={end} onBlur={end}
    onValueChange={([next]) => {
      // A reversal inside a frame still compares against the thumb's latest
      // value, rather than the last published preview value.
      if (dragging.current) setLocal(next)
      change(next)
      if (!dragging.current) finish()
    }} /><output>{shown}%</output></div>
}
