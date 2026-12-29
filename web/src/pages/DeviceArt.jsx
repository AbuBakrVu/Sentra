// Рисунки устройств для карты: по виду сразу понятно, что это. Каждый описан
// один раз в <DeviceArtDefs>, на карте стоят ссылки, поэтому большая сеть не тяжелеет.
import './DeviceArt.css'

// Корпус в объёме: лицевая сторона, верх и бок.
function Box({ x, y, w, h, d = 7, front = 'a-body' }) {
  return <>
    <path className="a-top" d={`M${x},${y}l${d},${-d}h${w}l${-d},${d}Z`} />
    <path className="a-side" d={`M${x + w},${y}l${d},${-d}v${h}l${-d},${d}Z`} />
    <rect className={front} x={x} y={y} width={w} height={h} />
  </>
}
const grid = (n, f) => Array.from({ length: n }, (_, i) => f(i))

const tower = <>
  <Box x={15} y={14} w={26} h={44} d={9} />
  {grid(3, (i) => <path key={i} className="a-slot" d={`M19,${21 + i * 6}h18`} />)}
  {grid(3, (i) => <path key={i} className="a-on" d={`M33,${21 + i * 6}h4`} />)}
  <circle className="a-hole" cx="28" cy="42" r="3" />
  <rect className="a-dark" x="18" y="49" width="20" height="6" />
  {grid(4, (i) => <path key={i} className="a-on" d={`M${20 + i * 4.5},52h2.4`} />)}
</>
const cube = (x, y) => <g key={x + '-' + y}>
  <path className="a-cube-t" d={`M${x},${y}l8,-4.5 8,4.5 -8,4.5Z`} /><path className="a-cube-l" d={`M${x},${y}v9l8,4.5v-9Z`} /><path className="a-cube-r" d={`M${x + 16},${y}v9l-8,4.5v-9Z`} /></g>

const art = {
  switch: <>
    <Box x={3} y={27} w={50} h={19} d={8} />
    <rect className="a-dark" x="6" y="30.5" width="37" height="12" rx="1" />
    {grid(12, (i) => <rect key={i} className="a-port" x={7.6 + (i % 6) * 5.9} y={i < 6 ? 31.8 : 37.2} width="4.5" height="4" />)}
    {grid(3, (i) => <path key={i} className="a-on" d={`M46,${32 + i * 4.5}h4`} />)}
  </>,
  hub: <>
    <Box x={9} y={31} w={38} h={14} d={7} />
    {grid(5, (i) => <rect key={i} className="a-hole" x={12.5 + i * 6.6} y="36" width="4.6" height="5" />)}
  </>,
  router: <>
    <path className="a-blue-d" d="M6,27v13c0,7 11.6,12 26,12s26,-5 26,-12v-13Z" />
    <ellipse className="a-blue" cx="32" cy="27" rx="26" ry="13" />
    <path className="a-arrow" d="M28,24.5 18,20.5M18,24.3v-3.8h5.5M36,29.5l10,4M46,29.7v3.8h-5.5M46.5,20.5 37,24.5M42.3,25h-5.3v-3.7M17.5,33.5l9.5,-4M21.7,29h5.3v3.7" />
  </>,
  firewall: <>
    <Box x={5} y={18} w={44} h={36} d={8} front="a-brick" />
    <path className="a-mortar" d="M5,27h44M5,36h44M5,45h44M19.7,18v9M34.3,18v9M12.5,27v9M27,27v9M41.5,27v9M19.7,36v9M34.3,36v9M12.5,45v9M27,45v9M41.5,45v9" />
    <path className="a-shield" d="M45,29l12,4v9.5c0,8 -5.5,13 -12,15.5c-6.5,-2.5 -12,-7.5 -12,-15.5v-9.5Z" />
    <path className="a-arrow" d="M39.5,43.5l4,4.2 7.5,-8.5" />
  </>,
  ap: <>
    <path className="a-wave" d="M14,25a25,25 0 0 1 36,0M20.5,31a16,16 0 0 1 23,0M27,36.7a7.5,7.5 0 0 1 10,0" />
    <path className="a-side" d="M8,47c0,5.5 10.7,9 24,9s24,-3.5 24,-9Z" />
    <ellipse className="a-top" cx="32" cy="47" rx="24" ry="6.5" />
    <ellipse className="a-led" cx="32" cy="47" rx="4" ry="1.5" />
  </>,
  server: tower,
  hypervisor: <>
    <g transform="translate(-9,0)">{tower}</g>
    {cube(37, 35)}{cube(29, 47)}{cube(45, 47)}
  </>,
  vm: <>
    <rect className="a-vm" x="6" y="9" width="52" height="46" rx="5" />
    <path className="a-vm-bar" d="M6,19h52" />
    <path className="a-dots" d="M12,14h.01M17,14h.01M22,14h.01" />
    <g transform="translate(8,9) scale(1.5)">{cube(8, 14.5)}</g>
  </>,
  nas: <>
    <Box x={9} y={18} w={38} h={36} d={8} />
    {grid(4, (i) => <g key={i}><rect className="a-dark" x={12.5 + i * 8.2} y="22" width="6.6" height="22" rx="1" /><path className="a-slot-l" d={`M${15.8 + i * 8.2},26v9`} /><path className="a-on" d={`M${14.3 + i * 8.2},40.5h3`} /></g>)}
    <path className="a-slot" d="M13,49h16" /><circle className="a-led" cx="42" cy="49" r="1.8" />
  </>,
  pc: <>
    <path className="a-side" d="M27,41h10l2,9h-14Z" />
    <rect className="a-dark" x="6" y="8" width="52" height="35" rx="3" />
    <rect className="a-screen" x="9.5" y="11.5" width="45" height="28" />
    <path className="a-shine" d="M9.5,11.5h27l-15,28h-12Z" />
    <path className="a-body" d="M14,50h36l4,7h-44Z" /><path className="a-slot" d="M16,53.5h32" />
  </>,
  printer: <>
    <path className="a-paper" d="M18,8h28v18h-28Z" /><path className="a-slot" d="M23,14h18M23,19h12" />
    <path className="a-top" d="M11,25h42l5,8h-52Z" />
    <rect className="a-body" x="6" y="33" width="52" height="17" rx="2" />
    <rect className="a-screen" x="11" y="36.5" width="11" height="5" /><circle className="a-led" cx="51" cy="39" r="2" />
    <path className="a-paper" d="M16,45h32l3,12h-38Z" /><path className="a-slot" d="M21,50h22" />
  </>,
  camera: <>
    <path className="a-side" d="M50,40h7v18h-7Z" /><path className="a-arm" d="M52,49h-14v-11" />
    <g transform="rotate(10 30 27)">
      <rect className="a-body" x="10" y="18" width="42" height="18" rx="4" />
      <path className="a-top" d="M5,13h45a4,4 0 0 1 4,4v3h-49Z" />
      <rect className="a-dark" x="6" y="19" width="12" height="16" rx="3" />
      <circle className="a-lens" cx="12" cy="27" r="4.3" /><circle className="a-alarm" cx="46" cy="30" r="1.8" />
    </g>
  </>,
  phone: <>
    <path className="a-body" d="M22,16h32l5,38h-42Z" />
    <rect className="a-screen" x="28" y="20.5" width="23" height="11" />
    {grid(9, (i) => <rect key={i} className="a-key" x={28.5 + (i % 3) * 8} y={35.5 + Math.floor(i / 3) * 5.7} width="5.8" height="3.7" rx=".8" />)}
    <path className="a-dark" d="M8,12c0,-3 2,-5 5,-5h5c3,0 5,2 5,5v5c0,2 -3,2 -3,5v18c0,3 3,3 3,5v6c0,3 -2,5 -5,5h-5c-3,0 -5,-2 -5,-5Z" />
  </>,
  net: <path className="a-cloud" d="M18,50a12,12 0 0 1 -1.5,-23.8a16.5,16.5 0 0 1 31.2,-2.7a13.3,13.3 0 0 1 -1.2,26.5Z" />,
  unknown: <>
    <Box x={9} y={20} w={38} h={34} d={8} />
    <path className="a-ask" d="M22.5,33a5.8,5.8 0 1 1 8.5,5.1c-2,1.1 -2.9,2.2 -2.9,4M28.1,47.5v.01" />
  </>,
}

export function DeviceArtDefs() {
  return <svg className="art-defs" width="0" height="0" aria-hidden="true"><defs>
    {Object.entries(art).map(([t, body]) => <symbol key={t} id={`art-${t}`} viewBox="0 0 64 64"><g className="artg">{body}</g></symbol>)}</defs></svg>
}

export default function DeviceArt({ type, size = 40, ...rest }) {
  return <svg className="art" width={size} height={size} viewBox="0 0 64 64" aria-hidden="true" {...rest}><use href={`#art-${art[type] ? type : 'unknown'}`} /></svg>
}
