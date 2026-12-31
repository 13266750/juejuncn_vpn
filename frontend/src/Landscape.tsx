// Decorative contour lines. They do not represent traffic or health samples.
export function Landscape() {
  return <svg className="landscape" viewBox="0 0 440 210" preserveAspectRatio="xMaxYMax slice" aria-hidden="true">
    <defs>
      <linearGradient id="fade">
        <stop stopColor="white" stopOpacity="0" />
        <stop offset=".42" stopColor="white" />
      </linearGradient>
      <mask id="horizon"><rect width="440" height="210" fill="url(#fade)" /></mask>
    </defs>
    <g mask="url(#horizon)">
      <circle cx="312" cy="84" r="43" fill="currentColor" opacity=".10" />
      <circle cx="312" cy="84" r="56" fill="none" stroke="currentColor" strokeDasharray="1 5" opacity=".48" />
      {Array.from({ length: 28 }, (_, i) => <path key={i} fill="none" stroke="currentColor" opacity={0.28 + i * .008}
        d={`M-10 ${116+i*4} C90 ${146+i*2} 152 ${36+i*6} 221 ${87+i*4.3} S342 ${193+i*2} 460 ${39+i*5}`} />)}
      {Array.from({ length: 21 }, (_, i) => <path key={i} fill="none" stroke="currentColor" opacity=".36"
        d={`M35 ${205+i*2} C151 ${214+i*2} 214 ${80+i*7} 304 ${118+i*4} S403 ${157+i*4} 465 ${93+i*6}`} />)}
    </g>
  </svg>
}
