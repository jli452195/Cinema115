import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

async function loadModule(relativePath) {
  const targetUrl = new URL(relativePath, import.meta.url)
  try {
    return await import(targetUrl.href)
  } catch {
    const ts = await import('typescript')
    const source = await readFile(fileURLToPath(targetUrl), 'utf8')
    const { outputText } = ts.default.transpileModule(source, {
      compilerOptions: { module: ts.default.ModuleKind.ESNext, target: ts.default.ScriptTarget.ES2022 },
    })
    return import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)
  }
}

const mq = await loadModule('../src/utils/mediaQuality.ts')

const sampleCatalog = [
  {
    id: 'resolution',
    label: '分辨率',
    items: [
      { id: '2160p', label: '2160p / 4K' },
      { id: '1080p', label: '1080p' },
    ],
  },
  {
    id: 'source',
    label: '片源',
    items: [
      { id: 'remux', label: 'Remux' },
      { id: 'webdl', label: 'WEB-DL' },
    ],
  },
]

const presetCatalog = [
  ...sampleCatalog,
  { id: 'videoCodec', label: '视频编码', items: [{ id: 'hevc', label: 'HEVC' }] },
  { id: 'bitDepth', label: '位深', items: [] },
  { id: 'audio', label: '音轨', items: [{ id: 'mandarin', label: '国语音轨' }] },
  { id: 'subtitles', label: '字幕', items: [] },
  { id: 'fileSize', label: '文件大小', items: [] },
  { id: 'videoBitrate', label: '视频码率', items: [] },
]

test('评分预设使用服务端目录和默认分值，仅替换评分组并保留两种洗版规则', () => {
  const defaults = mq.normalizePolicyForCatalog(undefined, presetCatalog)
  defaults.groups.forEach((group, index) => { group.weight = [5, 5, 2, 1, 2, 2, 2, 2][index] })
  defaults.groups[2].items[0].points = 8
  const presets = mq.buildScoringPresets(defaults, presetCatalog)
  const draft = mq.cloneMediaQualityPolicy(defaults)
  draft.slots[0].capacity = 4
  draft.retention = mq.buildDefaultRetentionFromSlots(draft.slots)
  Object.assign(draft.retention, { mode: 'priority', allowedRanges: ['hdr'], preserve: ['zh'], fallbackEnabled: true })
  draft.retention.priorities.reverse()
  const original = structuredClone(draft)
  assert.equal(mq.identifyScoringPreset(draft, presets), 'quality')
  for (const [name, weights] of [
    ['balanced', [5, 3, 3, 1, 2, 3, 0, 1]],
    ['chinese', [4, 3, 2, 0, 6, 6, 1, 1]],
    ['quality', [5, 5, 2, 1, 2, 2, 2, 2]],
  ]) {
    const next = mq.applyScoringPreset(draft, presets, name)
    assert.deepEqual(next.groups.map(group => group.weight), weights)
    assert.deepEqual(next.retention, original.retention)
    assert.deepEqual(next.slots, original.slots)
    assert.deepEqual(mq.validateMediaQualityPolicy(next, presetCatalog), [])
    assert.equal(mq.identifyScoringPreset(next, presets), name)
    assert.equal(next.groups[2].items[0].points, 8)
    if (name === 'quality') assert.deepEqual(next.groups, defaults.groups)
    if (name === 'balanced') assert.equal(next.groups[1].items[1].points, 9)
    if (name === 'chinese') assert.equal(next.groups[4].items[0].points, 10)
    next.groups[0].weight++
    assert.equal(mq.identifyScoringPreset(next, presets), 'custom')
    next.groups[0].weight--
    next.groups[0].items[0].points--
    assert.equal(mq.identifyScoringPreset(next, presets), 'custom')
  }
  assert.deepEqual(draft, original)
  assert.deepEqual(presets.quality, defaults.groups)
})

test('评分重心按权重排序，同权重沿用目录顺序，不纳入零权重', () => {
  const policy = mq.normalizePolicyForCatalog(undefined, presetCatalog)
  const focus = () => mq.scoringFocus(policy, presetCatalog)
  assert.equal(focus(), '当前所有维度均未计分')
  policy.groups[1].weight = 5
  assert.equal(focus(), '当前侧重：片源')
  policy.groups[0].weight = 5
  assert.equal(focus(), '当前侧重：分辨率 · 片源')
  policy.groups[4].weight = 6
  policy.groups[5].weight = 6
  assert.equal(focus(), '当前侧重：音轨 · 字幕')
})

test('normalizePolicyForCatalog preserves catalog order and fills complete fields', () => {
  const normalized = mq.normalizePolicyForCatalog(
    {
      groups: [
        { id: 'source', weight: 4, items: [{ id: 'webdl', points: 10 }] },
      ],
      slots: [{ id: 'hdr', capacity: 3 }],
    },
    sampleCatalog,
  )

  assert.deepEqual(normalized, {
    groups: [
      {
        id: 'resolution',
        weight: 0,
        items: [
          { id: '2160p', points: 0 },
          { id: '1080p', points: 0 },
        ],
      },
      {
        id: 'source',
        weight: 4,
        items: [
          { id: 'remux', points: 0 },
          { id: 'webdl', points: 10 },
        ],
      },
    ],
    slots: [
      { id: 'dv', capacity: 1 },
      { id: 'hdr', capacity: 3 },
      { id: 'sdr', capacity: 1 },
    ],
  })
})

test('expandedItemScore and formatSignedScore avoid -0 and format signs cleanly', () => {
  assert.equal(Object.is(mq.expandedItemScore(0, -25), 0), true)
  assert.equal(mq.expandedItemScore(5, 20), 100)
  assert.equal(mq.expandedItemScore(3, -15), -45)
  assert.equal(mq.formatSignedScore(100), '+100')
  assert.equal(mq.formatSignedScore(-45), '-45')
  assert.equal(mq.formatSignedScore(0), '0')
})

test('validateMediaQualityPolicy enforces integer bounds for weights, points, and capacities', () => {
  const valid = mq.normalizePolicyForCatalog(
    {
      groups: [
        { id: 'resolution', weight: 10, items: [{ id: '2160p', points: 100 }, { id: '1080p', points: -100 }] },
        { id: 'source', weight: 0, items: [{ id: 'remux', points: 0 }, { id: 'webdl', points: 50 }] },
      ],
      slots: [
        { id: 'dv', capacity: 1 },
        { id: 'hdr', capacity: 5 },
        { id: 'sdr', capacity: 2 },
      ],
    },
    sampleCatalog,
  )
  assert.deepEqual(mq.validateMediaQualityPolicy(valid, sampleCatalog), [])

  const invalid = mq.cloneMediaQualityPolicy(valid)
  invalid.groups[0].weight = 11
  invalid.groups[0].items[0].points = 101
  invalid.groups[1].items[0].points = 1.5
  invalid.slots[0].capacity = 0
  const issues = mq.validateMediaQualityPolicy(invalid, sampleCatalog)
  assert.equal(issues.length, 4)
})

test('parsePreviewCandidates enforces max 40 items, 1024 UTF-8 bytes, and non-emby IDs', () => {
  const parsed = mq.parsePreviewCandidates('  Movie.2160p.DV.mkv  \n\nMovie.1080p.SDR.mkv\n')
  assert.equal(parsed.error, '')
  assert.equal(parsed.count, 2)
  assert.deepEqual(parsed.candidates, [
    { id: 'cand-1', name: 'Movie.2160p.DV.mkv' },
    { id: 'cand-2', name: 'Movie.1080p.SDR.mkv' },
  ])
  for (const item of parsed.candidates) {
    assert.equal(item.id.startsWith('emby:'), false)
  }

  const fortyOne = Array.from({ length: 41 }, (_, i) => `Release.${i + 1}.mkv`).join('\n')
  const tooMany = mq.parsePreviewCandidates(fortyOne)
  assert.match(tooMany.error, /最多评估 40 个/)

  // 342 个中文字符 = 1026 UTF-8 字节 > 1024 字节
  const longCjk = '中'.repeat(342)
  const oversized = mq.parsePreviewCandidates(`ok.mkv\n${longCjk}`)
  assert.equal(oversized.oversizedLines.length, 1)
  assert.equal(oversized.oversizedLines[0].line, 2)
  assert.equal(oversized.oversizedLines[0].bytes, 1026)
  assert.match(oversized.error, /1024 UTF-8 字节/)
})

test('buildPreviewWork enforces TMDB ID range, omits movie season/episode, and requires bounded tv season/episode', () => {
  const movie = mq.buildPreviewWork({
    enabled: true,
    kind: 'movie',
    tmdbId: '2147483647',
    season: '1',
    episode: '2',
  })
  assert.equal(movie.error, '')
  assert.deepEqual(movie.work, { kind: 'movie', tmdbId: 2147483647 })
  assert.equal('season' in movie.work, false)
  assert.equal('episode' in movie.work, false)

  const tvSpecial = mq.buildPreviewWork({
    enabled: true,
    kind: 'tv',
    tmdbId: '1399',
    season: '0',
    episode: '0',
  })
  assert.equal(tvSpecial.error, '')
  assert.deepEqual(tvSpecial.work, { kind: 'tv', tmdbId: 1399, season: 0, episode: 0 })

  const tvMax = mq.buildPreviewWork({
    enabled: true,
    kind: 'tv',
    tmdbId: '1',
    season: '1000',
    episode: '10000',
  })
  assert.equal(tvMax.error, '')
  assert.deepEqual(tvMax.work, { kind: 'tv', tmdbId: 1, season: 1000, episode: 10000 })

  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'movie', tmdbId: '0', season: '', episode: '' }).error,
    /1–2147483647/,
  )
  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'movie', tmdbId: '2147483648', season: '', episode: '' }).error,
    /1–2147483647/,
  )
  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'tv', tmdbId: '1399', season: '', episode: '1' }).error,
    /季号/,
  )
  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'tv', tmdbId: '1399', season: '1', episode: '' }).error,
    /集号/,
  )
  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'tv', tmdbId: '1399', season: '1001', episode: '1' }).error,
    /0–1000/,
  )
  assert.match(
    mq.buildPreviewWork({ enabled: true, kind: 'tv', tmdbId: '1399', season: '1', episode: '10001' }).error,
    /0–10000/,
  )
})

test('partitionPreviewResults and inferred SDR detection follow real backend contract', () => {
  const response = {
    revision: `mediaquality-v1:${'a'.repeat(64)}`,
    candidates: [
      {
        id: 'emby:101',
        name: 'Movie.2160p.DV.Remux.mkv',
        current: true,
        slotId: 'dv',
        slotState: 'known',
        slotSource: 'emby_filename',
        status: 'ranked',
        score: 500,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'cand-1',
        name: 'Movie.2160p.DV.WEB-DL.mkv',
        slotId: 'dv',
        slotState: 'known',
        slotSource: 'title',
        status: 'ranked',
        score: 420,
        breakdown: [],
        unknown: ['subtitles'],
        conflicts: [],
      },
      {
        id: 'cand-2',
        name: 'Movie.1080p.x265.mkv',
        slotHint: 'sdr',
        slotState: 'inferred',
        slotSource: 'inferred',
        status: 'unclassified',
        inferred: true,
        inferredFields: ['dynamicRange'],
        score: 180,
        breakdown: [],
        unknown: ['dynamicRange'],
        conflicts: [],
      },
      {
        id: 'cand-3',
        name: 'Movie.2160p.DV.SDR.Conflict.mkv',
        slotState: 'conflict',
        slotSource: 'title',
        status: 'unclassified',
        inferred: true,
        inferredFields: ['audio'],
        score: 150,
        breakdown: [],
        unknown: [],
        conflicts: ['dynamicRange'],
      },
    ],
    slots: [
      { id: 'dv', candidateIds: ['emby:101'], rankedCandidateIds: ['emby:101', 'cand-1'] },
      { id: 'hdr', candidateIds: [], rankedCandidateIds: [] },
      { id: 'sdr', candidateIds: [], rankedCandidateIds: [] },
    ],
    libraryStatus: 'ready',
  }

  const partitioned = mq.partitionPreviewResults(response)
  assert.equal(partitioned.totalCandidates, 4)
  assert.equal(partitioned.embyCount, 1)

  const dv = partitioned.slots.find(slot => slot.id === 'dv')
  assert.equal(dv.items.length, 2)
  assert.equal(dv.recommendedCount, 1)
  assert.equal(dv.recommendedIds.has('emby:101'), true)
  assert.equal(dv.recommendedIds.has('cand-1'), false)

  assert.equal(partitioned.unclassified.length, 2)
  const inferredSdr = partitioned.unclassified.find(item => item.id === 'cand-2')
  const conflictedWithInferredAudio = partitioned.unclassified.find(item => item.id === 'cand-3')
  assert.equal(mq.isInferredSdrCandidate(inferredSdr), true)
  assert.equal(mq.isInferredSdrCandidate(conflictedWithInferredAudio), false)

  // 即使冲突条目同时带 slotHint='sdr'，也绝不能标为推定 SDR
  assert.equal(
    mq.isInferredSdrCandidate({
      ...conflictedWithInferredAudio,
      slotHint: 'sdr',
    }),
    false,
  )

  assert.equal(mq.resolveEvidenceSourceLabel('emby_filename'), 'Emby 文件名')
  assert.equal(mq.resolveEvidenceSourceLabel('emby_name'), 'Emby 显示名')
  assert.equal(mq.resolveSlotStateLabel('known'), '已明确分槽')
  assert.equal(mq.resolveUnknownFieldLabel('dynamicRange', sampleCatalog), '动态范围')
  assert.equal(mq.resolveUnknownFieldLabel('resolution', sampleCatalog), '分辨率')

  const emptyPartitioned = mq.partitionPreviewResults({
    revision: `mediaquality-v1:${'b'.repeat(64)}`,
    candidates: [],
    slots: [],
  })
  assert.equal(emptyPartitioned.totalCandidates, 0)
  assert.equal(emptyPartitioned.slots.length, 3)
  assert.equal(emptyPartitioned.unclassified.length, 0)
})

test('ranked inferred SDR enters the SDR slot and pending candidates have distinct reasons', () => {
  const response = {
    revision: `mediaquality-v3:${'c'.repeat(64)}`,
    candidates: [
      {
        id: 'cand-sdr-known',
        name: 'Dune.Part.Two.2024.1080p.BluRay.SDR.x264.8bit.DTS-HD.MA.5.1.CHS-GroupC.mkv',
        slotId: 'sdr',
        slotState: 'known',
        slotSource: 'filename',
        status: 'ranked',
        score: 120,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'cand-sdr-inferred',
        name: 'The.Ramparts.of.Ice.S01E11.Inversion.1080p.NF.WEB-DL.DUAL.AAC2.0.H.264-VARYG.mkv',
        slotId: 'sdr',
        slotState: 'inferred',
        slotSource: 'filename',
        status: 'ranked',
        score: 93,
        breakdown: [],
        unknown: [],
        conflicts: [],
        inferred: true,
        inferredFields: ['dynamicRange'],
      },
      {
        id: 'cand-4k-inferred',
        name: 'Dune.Part.Two.2024.2160p.WEB-DL.H.265.DDP5.1-GroupD.mkv',
        slotHint: 'sdr',
        slotState: 'inferred',
        slotSource: 'filename',
        status: 'unclassified',
        score: 160,
        breakdown: [],
        unknown: [],
        conflicts: [],
        inferred: true,
        inferredFields: ['dynamicRange'],
      },
      {
        id: 'cand-unknown',
        name: 'Mystery.Release.2024.mkv',
        slotState: 'unknown',
        status: 'unclassified',
        score: 0,
        breakdown: [],
        unknown: ['dynamicRange', 'resolution'],
        conflicts: [],
      },
      {
        id: 'cand-conflict',
        name: 'Dune.2024.2160p.HDR10.SDR.AAC-GroupE.mkv',
        slotState: 'conflict',
        status: 'unclassified',
        score: 80,
        breakdown: [],
        unknown: [],
        conflicts: ['dynamicRange'],
        inferred: true,
        inferredFields: ['audio'],
      },
    ],
    slots: [
      { id: 'dv', candidateIds: [], rankedCandidateIds: [] },
      { id: 'hdr', candidateIds: [], rankedCandidateIds: [] },
      { id: 'sdr', candidateIds: ['cand-sdr-known'], rankedCandidateIds: ['cand-sdr-known', 'cand-sdr-inferred'] },
    ],
  }

  const partitioned = mq.partitionPreviewResults(response)
  const sdr = partitioned.slots.find(slot => slot.id === 'sdr')
  assert.equal(sdr.items.length, 2)
  assert.deepEqual(sdr.items.map(item => item.id), ['cand-sdr-known', 'cand-sdr-inferred'])

  const knownSdr = sdr.items[0]
  const rankedInferredSdr = sdr.items[1]
  assert.equal(mq.isRankedInferredSdrCandidate(knownSdr), false)
  assert.equal(mq.isRankedInferredSdrCandidate(rankedInferredSdr), true)
  assert.equal(mq.isInferredSdrCandidate(rankedInferredSdr), false)
  assert.equal(mq.resolveSlotStateLabel(rankedInferredSdr.slotState, rankedInferredSdr.status), '无明确范围，已按文件名推定分槽')
  assert.equal(mq.resolveSlotStateLabel(knownSdr.slotState, knownSdr.status), '已明确分槽')

  assert.equal(partitioned.unclassified.length, 3)
  const unclassified4k = partitioned.unclassified.find(item => item.id === 'cand-4k-inferred')
  const unknownItem = partitioned.unclassified.find(item => item.id === 'cand-unknown')
  const conflictItem = partitioned.unclassified.find(item => item.id === 'cand-conflict')

  assert.equal(mq.isInferredSdrCandidate(unclassified4k), true)
  assert.equal(mq.isRankedInferredSdrCandidate(unclassified4k), false)
  assert.match(mq.resolveUnclassifiedReason(unclassified4k), /分辨率或片源/)

  assert.equal(mq.isInferredSdrCandidate(unknownItem), false)
  assert.match(mq.resolveUnclassifiedReason(unknownItem), /缺少足够的动态范围证据/)

  assert.equal(mq.isInferredSdrCandidate(conflictItem), false)
  assert.equal(mq.isRankedInferredSdrCandidate(conflictItem), false)
  assert.match(mq.resolveUnclassifiedReason(conflictItem), /冲突/)
})

test('mediaQualityPreviewInputSignature detects weight, candidate, and work changes', () => {
  const policyA = mq.normalizePolicyForCatalog(
    { groups: [{ id: 'resolution', weight: 5, items: [{ id: '2160p', points: 20 }] }], slots: [{ id: 'dv', capacity: 1 }] },
    sampleCatalog,
  )
  const policyB = mq.cloneMediaQualityPolicy(policyA)
  policyB.groups[0].weight = 6

  const sig1 = mq.mediaQualityPreviewInputSignature(policyA, [{ id: 'cand-1', name: 'A.mkv' }])
  const sig2 = mq.mediaQualityPreviewInputSignature(policyB, [{ id: 'cand-1', name: 'A.mkv' }])
  const sig3 = mq.mediaQualityPreviewInputSignature(policyA, [{ id: 'cand-1', name: 'B.mkv' }])
  const sig4 = mq.mediaQualityPreviewInputSignature(policyA, [{ id: 'cand-1', name: 'A.mkv' }], { kind: 'movie', tmdbId: 1 })

  assert.notEqual(sig1, sig2)
  assert.notEqual(sig1, sig3)
  assert.notEqual(sig1, sig4)
})

test('parsePreviewCandidates keeps raw ED2K links up to 4096 UTF-8 bytes and merges 115 share candidates under shared 40 limit', () => {
  const longEd2kName = 'A'.repeat(1200)
  const validEd2k = `ed2k://|file|${longEd2kName}.2160p.DV.mkv|26843545600|0123456789ABCDEF0123456789ABCDEF|/`
  const shareFile = mq.buildShare115CandidateDraft({
    id: 'f-1',
    name: 'Dune.Part.Two.2024.2160p.DV.Remux.mkv',
    size: 26843545600,
    directory: false,
    sha1: 'abc',
  })
  assert.deepEqual(shareFile, {
    key: 'f-1:abc:26843545600',
    name: 'Dune.Part.Two.2024.2160p.DV.Remux.mkv',
    sizeBytes: '26843545600',
    sizeSource: 'share115',
  })

  const parsed = mq.parsePreviewCandidates(`Movie.1080p.SDR.mkv\n${validEd2k}`, [shareFile])
  assert.equal(parsed.error, '')
  assert.equal(parsed.count, 3)
  assert.equal(parsed.ed2kCount, 1)
  assert.equal(parsed.shareCount, 1)
  assert.equal(parsed.candidates[1].name, validEd2k)
  assert.equal(parsed.candidates[2].sizeBytes, '26843545600')
  assert.equal(parsed.candidates[2].sizeSource, 'share115')
  for (const item of parsed.candidates) {
    assert.equal(item.id.startsWith('emby:'), false)
  }

  const oversizedEd2k = `ed2k://|file|${'B'.repeat(4100)}.mkv|1234|0123456789ABCDEF0123456789ABCDEF|/`
  assert.match(mq.parsePreviewCandidates(oversizedEd2k).error, /4096 UTF-8 字节/)

  const thirtyNineLines = Array.from({ length: 39 }, (_, i) => `Movie.${i + 1}.mkv`).join('\n')
  const secondShare = mq.buildShare115CandidateDraft({
    id: 'f-2',
    name: 'Movie.40.mkv',
    size: 1024,
    directory: false,
  })
  assert.equal(mq.parsePreviewCandidates(thirtyNineLines, [shareFile]).error, '')
  assert.match(mq.parsePreviewCandidates(thirtyNineLines, [shareFile, secondShare]).error, /最多评估 40 个/)
})

test('buildShare115CandidateDraft filters directories/non-videos and treats unsafe or non-positive sizes as unknown', () => {
  assert.equal(
    mq.buildShare115CandidateDraft({ id: 'd-1', name: 'Season 01', size: 0, directory: true }),
    undefined,
  )
  assert.equal(
    mq.buildShare115CandidateDraft({ id: 's-1', name: 'Movie.zh.ass', size: 12000, directory: false }),
    undefined,
  )

  const zeroSize = mq.buildShare115CandidateDraft({ id: 'v-1', name: 'Movie.1080p.mkv', size: 0, directory: false })
  assert.equal(zeroSize.name, 'Movie.1080p.mkv')
  assert.equal('sizeBytes' in zeroSize, false)
  assert.equal('sizeSource' in zeroSize, false)

  const unsafeSize = mq.buildShare115CandidateDraft({
    id: 'v-2',
    name: 'Movie.2160p.mkv',
    size: Number.MAX_SAFE_INTEGER + 10,
    directory: false,
  })
  assert.equal('sizeBytes' in unsafeSize, false)
  assert.equal('sizeSource' in unsafeSize, false)
})

test('formatDecimalBytes and formatDecimalBitrate preserve BigInt precision beyond MAX_SAFE_INTEGER', () => {
  assert.equal(mq.formatDecimalBytes('26843545600'), '25 GiB')
  assert.equal(mq.formatDecimalBytes('9007199254740993'), '8192 TiB')
  assert.equal(mq.formatDecimalBytes('0'), '')
  assert.equal(mq.formatDecimalBytes('-100'), '')

  assert.equal(mq.formatDecimalBitrate('18500000'), '18.5 Mbps')
  assert.equal(mq.formatDecimalBitrate('9007199254740993'), '9007199254.74 Mbps')
  assert.equal(mq.formatDecimalBitrate('850000'), '850 kbps')
  assert.equal(mq.formatDecimalDuration ? '' : mq.formatDurationSeconds(6120), '1h 42m')
})

test('resolveSlotMetricSummary and partitionPreviewResults handle metric fields and legacy responses', () => {
  const catalogWithSizeRate = [
    ...sampleCatalog,
    { id: 'fileSize', label: '文件大小', items: [{ id: 'low', label: '偏小' }, { id: 'standard', label: '标准' }, { id: 'high', label: '偏大' }] },
    { id: 'videoBitrate', label: '视频码率', items: [{ id: 'low', label: '偏低' }, { id: 'standard', label: '标准' }, { id: 'high', label: '偏高' }] },
  ]

  assert.deepEqual(mq.resolveSlotMetricSummary('videoBitrate', 'applied', catalogWithSizeRate), {
    tone: 'applied',
    text: '已按视频码率计分',
  })
  assert.deepEqual(mq.resolveSlotMetricSummary('fileSize', 'missing', catalogWithSizeRate), {
    tone: 'warning',
    text: '文件大小资料缺失，未计入本槽总分',
  })
  assert.deepEqual(mq.resolveSlotMetricSummary('fileSize', 'incomparable', catalogWithSizeRate), {
    tone: 'warning',
    text: '文件大小条件不可比，未计入本槽总分',
  })
  assert.deepEqual(mq.resolveSlotMetricSummary('', 'disabled', catalogWithSizeRate), {
    tone: 'muted',
    text: '文件大小与视频码率未启用（权重为 0）',
  })
  assert.equal(mq.resolveSlotMetricSummary(undefined, undefined, catalogWithSizeRate), undefined)

  const partitioned = mq.partitionPreviewResults({
    revision: `mediaquality-v4:${'d'.repeat(64)}`,
    candidates: [],
    slots: [
      { id: 'dv', candidateIds: [], rankedCandidateIds: [], metric: 'videoBitrate', metricStatus: 'applied' },
      { id: 'hdr', candidateIds: [], rankedCandidateIds: [] },
      { id: 'sdr', candidateIds: [], rankedCandidateIds: [], metric: 'fileSize', metricStatus: 'incomparable' },
    ],
  })
  assert.equal(partitioned.slots[0].metric, 'videoBitrate')
  assert.equal(partitioned.slots[0].metricStatus, 'applied')
  assert.equal(partitioned.slots[1].metric, undefined)
  assert.equal(partitioned.slots[2].metricStatus, 'incomparable')
})

test('mediaQualityPreviewInputSignature tracks share sizeBytes, sizeSource, and comparisonKind changes', () => {
  const policy = mq.normalizePolicyForCatalog(
    { groups: [{ id: 'resolution', weight: 5, items: [{ id: '2160p', points: 20 }] }], slots: [{ id: 'dv', capacity: 1 }] },
    sampleCatalog,
  )
  const base = mq.mediaQualityPreviewInputSignature(policy, [{ id: 'share-1', name: 'A.mkv' }], undefined, '')
  const withSize = mq.mediaQualityPreviewInputSignature(
    policy,
    [{ id: 'share-1', name: 'A.mkv', sizeBytes: '1073741824', sizeSource: 'share115' }],
    undefined,
    '',
  )
  const withMovieKind = mq.mediaQualityPreviewInputSignature(
    policy,
    [{ id: 'share-1', name: 'A.mkv', sizeBytes: '1073741824', sizeSource: 'share115' }],
    undefined,
    'movie',
  )
  assert.notEqual(base, withSize)
  assert.notEqual(withSize, withMovieKind)
})

test('isVideoFileName aligns with DefaultVideoExtensions and rejects .strm/.bdmv', () => {
  const allowed = ['mp4', 'mkv', 'ts', 'iso', 'rmvb', 'avi', 'mov', 'mpeg', 'mpg', 'wmv', '3gp', 'asf', 'm4v', 'm2ts', 'webm']
  for (const ext of allowed) {
    assert.equal(mq.isVideoFileName(`Sample.Movie.${ext}`), true)
    assert.equal(mq.isVideoFileName(`Sample.Movie.${ext.toUpperCase()}`), true)
  }
  for (const blocked of ['Movie.strm', 'index.bdmv', 'Movie.zh.ass', 'poster.jpg', 'README']) {
    assert.equal(mq.isVideoFileName(blocked), false)
    assert.equal(
      mq.buildShare115CandidateDraft({ id: 'x', name: blocked, size: 1024, directory: false }),
      undefined,
    )
  }
})

test('getShare115NextOffset uses actual page length and stops on empty pages', () => {
  // 回包不足 100 条但总数更多时，下一页应从 offset + files.length 开始，避免跳过条目。
  assert.equal(mq.getShare115NextOffset(0, 60, 150), 60)
  assert.equal(mq.getShare115NextOffset(60, 60, 150), 120)
  assert.equal(mq.getShare115NextOffset(120, 30, 150), undefined)
  // 空页不能继续翻页，避免死循环。
  assert.equal(mq.getShare115NextOffset(60, 0, 150), undefined)
  assert.equal(mq.getShare115NextOffset(0, 0, 10), undefined)
})

test('slot metricReason, scopeSuggestion, and metricTieBreak pass through and gate same-episode suggestion cleanly', () => {
  const catalogWithSizeRate = [
    ...sampleCatalog,
    { id: 'fileSize', label: '文件大小', items: [{ id: 'low', label: '偏小' }, { id: 'standard', label: '标准' }, { id: 'high', label: '偏大' }] },
    { id: 'videoBitrate', label: '视频码率', items: [{ id: 'low', label: '偏低' }, { id: 'standard', label: '标准' }, { id: 'high', label: '偏高' }] },
  ]

  const partitioned = mq.partitionPreviewResults({
    revision: `mediaquality-v5:${'e'.repeat(64)}`,
    candidates: [],
    slots: [
      {
        id: 'dv',
        candidateIds: [],
        rankedCandidateIds: [],
        metric: 'fileSize',
        metricStatus: 'applied',
        metricTieBreak: true,
      },
      {
        id: 'hdr',
        candidateIds: [],
        rankedCandidateIds: [],
        metric: 'fileSize',
        metricStatus: 'incomparable',
        metricReason: 'specification',
      },
      {
        id: 'sdr',
        candidateIds: [],
        rankedCandidateIds: [],
        metric: 'fileSize',
        metricStatus: 'incomparable',
        metricReason: 'scope',
        scopeSuggestion: 'tv',
      },
    ],
  })

  const dv = partitioned.slots[0]
  const hdr = partitioned.slots[1]
  const sdr = partitioned.slots[2]

  assert.equal(dv.metricTieBreak, true)
  const dvSummary = mq.resolveSlotMetricSummary(dv.metric, dv.metricStatus, catalogWithSizeRate, dv)
  assert.equal(dvSummary.tone, 'applied')
  assert.match(dvSummary.detail, /同分优先保留在库/)

  const hdrSummary = mq.resolveSlotMetricSummary(hdr.metric, hdr.metricStatus, catalogWithSizeRate, hdr)
  assert.equal(hdrSummary.tone, 'warning')
  assert.match(hdrSummary.text, /实际规格不可比/)

  const sdrSummary = mq.resolveSlotMetricSummary(sdr.metric, sdr.metricStatus, catalogWithSizeRate, sdr)
  assert.equal(sdrSummary.tone, 'warning')
  assert.equal(sdrSummary.text, '自动识别无法确认这些文件属于同一作品')
  assert.equal(sdrSummary.suggestTvScope, true)
  assert.match(sdrSummary.detail, /整季或不同集请勿选择/)

  assert.equal(
    mq.canSuggestTvScopeForSlot(sdr, { comparisonKind: '', previewStale: false, workEnabled: false }),
    true,
  )
  assert.equal(
    mq.canSuggestTvScopeForSlot(sdr, { comparisonKind: 'tv', previewStale: false, workEnabled: false }),
    false,
  )
  assert.equal(
    mq.canSuggestTvScopeForSlot(sdr, { comparisonKind: '', previewStale: true, workEnabled: false }),
    false,
  )
  assert.equal(
    mq.canSuggestTvScopeForSlot(sdr, { comparisonKind: '', previewStale: false, workEnabled: true }),
    false,
  )
  assert.equal(
    mq.canSuggestTvScopeForSlot(hdr, { comparisonKind: '', previewStale: false, workEnabled: false }),
    false,
  )
})

test('retention policy normalization, validation, zh subtitle option, and dirty signature work for both modes', () => {
  const catalogWithSubs = [
    ...sampleCatalog,
    { id: 'subtitles', label: '字幕', items: [{ id: 'zh-styled-ass', label: '特效中字' }] },
  ]
  const subOptions = mq.getRetentionMatchOptions('subtitles', catalogWithSubs)
  assert.equal(subOptions.some(item => item.id === 'zh'), true)

  const policy = mq.normalizePolicyForCatalog(
    {
      groups: [{ id: 'resolution', weight: 5, items: [{ id: '2160p', points: 20 }] }],
      slots: [{ id: 'dv', capacity: 1 }, { id: 'hdr', capacity: 2 }, { id: 'sdr', capacity: 1 }],
      retention: {
        mode: 'priority',
        priorities: [
          { id: 'p-1', label: '4K 杜比', enabled: true, capacity: 3, match: { dynamicRanges: ['dv'], resolutions: ['2160p'] } },
          { id: 'p-2', label: '停用空条件', enabled: false, capacity: 1, match: {} },
        ],
        slots: [
          { id: 's-1', label: '4K HDR', enabled: true, capacity: 2, match: { dynamicRanges: ['hdr'] } },
        ],
        fallbackEnabled: true,
        allowedRanges: ['dv', 'hdr', 'sdr'],
        minResolution: '1080p',
        preserve: ['mandarin', 'zh'],
      },
    },
    catalogWithSubs,
  )

  // priority 规则容量自动归为 1，两种模式草稿均保留。
  assert.equal(policy.retention.priorities[0].capacity, 1)
  assert.equal(policy.retention.slots[0].capacity, 2)
  assert.deepEqual(mq.validateMediaQualityPolicy(policy, catalogWithSubs), [])

  // 启用规则无条件应报错，停用规则保留原条件不报错。
  const invalid = mq.cloneMediaQualityPolicy(policy)
  invalid.retention.priorities[1].enabled = true
  invalid.retention.slots[0].capacity = 6
  const issues = mq.validateMediaQualityPolicy(invalid, catalogWithSubs)
  assert.equal(issues.length, 2)

  // 修改保留策略应触发脏检测与预览过期签名变更。
  const switched = mq.cloneMediaQualityPolicy(policy)
  switched.retention.mode = 'slots'
  assert.notEqual(mq.mediaQualityPolicySignature(policy), mq.mediaQualityPolicySignature(switched))
  assert.notEqual(
    mq.mediaQualityPreviewInputSignature(policy, [{ id: 'cand-1', name: 'A.mkv' }]),
    mq.mediaQualityPreviewInputSignature(switched, [{ id: 'cand-1', name: 'A.mkv' }]),
  )
})

test('partitionPreviewResults handles priority lookup trace, fallback, protected/excluded/pending, and inferred SDR with custom slotId', () => {
  const response = {
    revision: `mediaquality-v6:${'f'.repeat(64)}`,
    mode: 'priority',
    fallbackStatus: 'skipped',
    candidates: [
      {
        id: 'cand-win',
        name: 'The.Ramparts.of.Ice.S01E01.1080p.WEB-DL.H.264.mkv',
        slotId: 'rule-sdr',
        dynamicRange: 'sdr',
        slotState: 'inferred',
        slotSource: 'filename',
        retentionStatus: 'selected',
        retentionReason: '命中顺位规则“1080p SDR”并排名第一',
        status: 'ranked',
        score: 93,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'emby:keep',
        name: 'Movie.1080p.Mandarin.mkv',
        current: true,
        dynamicRange: 'sdr',
        retentionStatus: 'protected',
        retentionReason: '在库版本含国语，受必保规则保护',
        status: 'ranked',
        score: 80,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'cand-low',
        name: 'Movie.720p.WEB-DL.mkv',
        dynamicRange: 'sdr',
        retentionStatus: 'excluded',
        retentionReason: '低于最低分辨率 1080p',
        status: 'ranked',
        score: 10,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'cand-pending',
        name: 'Movie.2160p.WEB-DL.mkv',
        slotHint: 'sdr',
        slotState: 'inferred',
        retentionStatus: 'pending',
        retentionReason: '4K 缺少动态范围标记，需确认',
        status: 'unclassified',
        score: 140,
        breakdown: [],
        unknown: ['dynamicRange'],
        conflicts: [],
      },
    ],
    slots: [
      { id: 'rule-dv', label: '4K 杜比', capacity: 1, status: 'empty', candidateIds: [], rankedCandidateIds: [] },
      { id: 'rule-off', label: '停用规则', capacity: 1, status: 'disabled', candidateIds: [], rankedCandidateIds: [] },
      { id: 'rule-sdr', label: '1080p SDR', capacity: 1, status: 'selected', candidateIds: ['cand-win'], rankedCandidateIds: ['cand-win'] },
      { id: 'fallback', label: '兜底保留', capacity: 1, status: 'skipped', fallback: true, candidateIds: [], rankedCandidateIds: [] },
    ],
  }

  const partitioned = mq.partitionPreviewResults(response)
  assert.equal(partitioned.mode, 'priority')
  assert.equal(partitioned.primaryWinners.length, 1)
  assert.equal(partitioned.primaryWinners[0].candidate.id, 'cand-win')
  assert.equal(partitioned.primaryWinners[0].slotLabel, '1080p SDR')

  assert.equal(partitioned.slots.length, 4)
  assert.equal(partitioned.slots[1].status, 'disabled')
  assert.equal(partitioned.slots[3].fallback, true)
  assert.equal(partitioned.slots[3].status, 'skipped')

  // 自定义规则 ID 下通过 dynamicRange='sdr' + slotState='inferred' 仍正确识别推定 SDR
  assert.equal(mq.isRankedInferredSdrCandidate(partitioned.primaryWinners[0].candidate), true)
  assert.equal(partitioned.protectedCandidates.length, 1)
  assert.equal(partitioned.excludedCandidates.length, 1)
  assert.equal(partitioned.unclassified.length, 1)
  assert.equal(mq.resolveUnclassifiedReason(partitioned.unclassified[0]), '4K 缺少动态范围标记，需确认')
  assert.deepEqual(mq.resolveRetentionSlotStatus({ status: 'unavailable', items: [] }), { label: '暂未评估', tone: 'warning' })
  assert.equal(mq.resolveFallbackStatusLabel('unavailable'), '条件不足，暂未评估兜底')
})

test('applySamplePreviewPreset sets movie scope and pauses Emby comparison without clearing work fields', () => {
  const work = { enabled: true, kind: 'tv', tmdbId: '1399', season: '1', episode: '2' }
  const preset = mq.applySamplePreviewPreset(work)
  assert.equal(preset.comparisonKind, 'movie')
  assert.match(preset.candidatesText, /Dune\.Part\.Two\.2024/)
  assert.equal(work.enabled, false)
  assert.equal(work.kind, 'tv')
  assert.equal(work.tmdbId, '1399')
  assert.equal(work.season, '1')
  assert.equal(work.episode, '2')
})

test('resolveRetentionSlotStatus distinguishes empty slots from matched candidates with no recommendation', () => {
  const response = {
    revision: `mediaquality-v7:${'1'.repeat(64)}`,
    mode: 'slots',
    candidates: [
      {
        id: 'dune-dv',
        name: 'Dune.Part.Two.2024.2160p.DV.mkv',
        slotId: 'dv',
        dynamicRange: 'dv',
        retentionStatus: 'pending',
        retentionReason: '尚未确认同部电影，暂无法自动保留',
        status: 'ranked',
        score: 210,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'dune-hdr',
        name: 'Dune.Part.Two.2024.2160p.HDR10.mkv',
        slotId: 'hdr',
        dynamicRange: 'hdr',
        retentionStatus: 'not-selected',
        retentionReason: '未达到保留条件',
        status: 'ranked',
        score: 180,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'emby:prot',
        name: 'Movie.1080p.Mandarin.mkv',
        current: true,
        slotId: 'sdr',
        dynamicRange: 'sdr',
        retentionStatus: 'protected',
        retentionReason: '在库含国语受保护',
        status: 'ranked',
        score: 90,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
      {
        id: 'cand-fb',
        name: 'Movie.720p.WEB-DL.mkv',
        slotId: 'fallback',
        dynamicRange: 'sdr',
        retentionStatus: 'fallback',
        retentionReason: '临时保底保留 1 份',
        status: 'ranked',
        score: 40,
        breakdown: [],
        unknown: [],
        conflicts: [],
      },
    ],
    slots: [
      { id: 'dv', label: '杜比视界', capacity: 1, status: 'empty', candidateIds: [], rankedCandidateIds: ['dune-dv'] },
      { id: 'hdr', label: '高动态范围', capacity: 1, status: 'empty', candidateIds: [], rankedCandidateIds: ['dune-hdr'] },
      { id: 'sdr', label: '标准动态范围', capacity: 1, status: 'empty', candidateIds: [], rankedCandidateIds: ['emby:prot'] },
      { id: 'empty-rule', label: '空规则', capacity: 1, status: 'empty', candidateIds: [], rankedCandidateIds: [] },
      { id: 'off-rule', label: '停用规则', capacity: 1, status: 'disabled', candidateIds: [], rankedCandidateIds: [] },
      { id: 'skip-rule', label: '跳过规则', capacity: 1, status: 'skipped', candidateIds: [], rankedCandidateIds: [] },
      { id: 'fallback', label: '兜底保留', capacity: 1, status: 'selected', fallback: true, candidateIds: ['cand-fb'], rankedCandidateIds: ['cand-fb'] },
    ],
  }

  const partitioned = mq.partitionPreviewResults(response)
  const byId = new Map(partitioned.slots.map(slot => [slot.id, slot]))

  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('dv')), { label: '已匹配 · 待确认', tone: 'warning' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('hdr')), { label: '未入选', tone: 'muted' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('sdr')), { label: '必保拦截', tone: 'warning' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('empty-rule')), { label: '未命中', tone: 'muted' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('off-rule')), { label: '已停用', tone: 'disabled' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('skip-rule')), { label: '后续未检查', tone: 'skipped' })
  assert.deepEqual(mq.resolveRetentionSlotStatus(byId.get('fallback')), { label: '已选中', tone: 'selected' })
  assert.equal(mq.resolveRetentionSlotStatus({ items: [] }), undefined)
})
