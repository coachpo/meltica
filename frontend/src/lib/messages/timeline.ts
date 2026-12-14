export const timeline = {
  'View data': '查看数据',
  Ratio: '比率',
  'Archive indexed by bar open time · UTC': '归档以开盘时间为索引 · UTC',
  'Exchange event time · UTC': '交易所事件时间 · UTC',
  'Event times are out of order.': '事件时间顺序异常。',
  'No observations to plot.': '没有可绘制的观测数据。',
  'No values in this view.': '此时段没有该项数据。',
  '{count} fills': '{count} 笔成交',
  'Pan earlier': '向前平移',
  'Pan later': '向后平移',
  'Zoom in': '放大',
  'Zoom out': '缩小',
  'Reset view': '重置视图',
  'Visible series': '显示序列',
  'Fill markers': '成交标记',
  '{visible} of {total} observations': '显示 {visible} / {total} 个数据点',
  'No corresponding market event for {count} fills. They remain in the ledger.':
    '{count} 笔成交没有对应的行情事件，仍可在明细中查看。',
  'Previous fill': '上一笔成交',
  'Next fill': '下一笔成交',
  'Inspect event': '查看事件',
  'Fills at event': '此事件的成交',
  'No fills at the selected event.': '所选事件没有成交。',
  'UTC · Hover or tap to inspect. Drag across time to zoom. Use the slider to step through simultaneous events.':
    'UTC · 悬停或点按查看数值。横向拖动以放大时段。用滑块逐一查看同一时刻的事件。',
  'Lines retain first, last and extreme values per pixel. Volume bars show event size, not a bucket total.':
    '折线保留每像素的首末值和极值。量柱表示单个事件的成交量，不是区间总量。',
  'Markers show execution prices. They can overlap at this scale. Step through fills to see the exact values.':
    '标记表示成交价，在当前比例下可能重叠。逐笔切换可查看精确数值。',
  'Shaded spans are unverified. The lines stop at gaps.': '阴影部分尚未核实。折线在缺口处断开。',
  mark: '标记价格',
  market: '行情',
  settlement: '结算',
  'Axis bounds': '纵轴刻度',
  'Exact axis bounds': '纵轴精确刻度',
  Series: '序列',
  'Axis top': '上端',
  'Axis bottom': '下端',
  'Scale endpoints include visible fill prices and any zero baseline.':
    '刻度范围包含已显示的成交价和零基线。',
  'Axis relative to {base}': '纵轴相对基准值 {base}',
  '{visible} of {total} events including valuations': '显示 {visible} / {total} 个事件（含估值）',
  'Fill {index} of {count} at this event': '此事件的第 {index} / {count} 笔成交',
  'Chart range': '图表时段',
  'Filter the loaded events by chart time. All events at the start are included. The end is excluded.':
    '按图表时间筛选已加载的事件，包含起点同一毫秒的全部事件，不含终点。',
  'Apply range': '应用时段',
  'Full chart range': '全部图表时段',
  'No loaded events in this interval.': '此时段没有已加载的事件。',
  'Show {id} on chart': '在图表中查看 {id}',
  contract: '张',
  contracts: '张',
  'Values at this event': '当前事件各项数值',
  'One event in this view. Expand the range to compare values.':
    '当前时段只有一个事件。请扩大范围对比数值。',
  'These events share a timestamp. Use the slider to inspect each one.':
    '这些事件发生在同一毫秒。用滑块逐一查看。',
  'This event is recorded within an unverified interval.': '该事件记录在一个未核实的时段内。',
  'The feed disconnected, skipped events or went more than {age} ms without a fresh trade. A trade at the boundary may still be valid.':
    '行情连接中断、事件跳号，或超过 {age} 毫秒未收到新成交。时段边界的成交仍可能有效。',
  'Inspect unverified intervals · UTC': '查看未核实时段 · UTC',
  'The selected interval is no longer loaded. Showing all loaded events.':
    '所选时段已不在当前数据中，现显示全部已加载事件。',
  'The selected event is no longer loaded. Check the visible time and sequence.':
    '所选事件已不在当前数据中，请核对现在显示的时间和序号。',
} as const;
