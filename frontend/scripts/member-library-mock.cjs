// 旧版设置、清理和关联专项用例只需模拟进入账号页时的只读查询。
module.exports = async function mockLibraryRead(page, administratorIds = []) {
  await page.route('**/api/admin/members/emby-libraries?*', async route => {
    if (route.request().method() !== 'GET') return route.fallback()
    const query = new URL(route.request().url()).searchParams
    const serverId = query.get('serverId') || 'main', embyUserId = query.get('embyUserId')
    const administrator = administratorIds.includes(embyUserId)
    await route.fulfill({ json: {
      serverId, embyUserId, administrator, all: administrator, libraries: [], enabledGuids: [],
      libraryAccess: { known: true, all: administrator },
    } })
  })
}
