import { expect, expectGoodPage, signIn, test } from './fixtures'

test('a task is created, changed and restored from its history', async ({ page }) => {
  test.setTimeout(90_000)
  await signIn(page)
  await page.goto('/tasks')
  await page.getByRole('link', { name: 'New task' }).first().click()
  await expect(page.getByRole('heading', { level: 1, name: 'New task' })).toBeVisible()

  await page.getByLabel('Name').fill('Summarise feed')
  await expect(page.getByLabel('Slug')).toHaveValue('summarise-feed')

  // A placeholder for an input the task does not declare is refused, on its tab.
  await page.getByRole('tab', { name: 'Input & Prompt' }).click()
  const prompt = page.getByRole('textbox', { name: 'Prompt', exact: true })
  await prompt.click()
  await page.keyboard.type('Read {{ input.url }} please.')
  await page.getByRole('button', { name: 'Create task' }).click()
  await expect(page.getByText(/input\.url/).last()).toBeVisible()
  await page.getByRole('tab', { name: /General/ }).click()
  await expect(page.getByRole('tab', { name: /Input & Prompt/ }).getByText('has problems')).toBeAttached()

  await page.getByRole('tab', { name: /Input & Prompt/ }).click()
  await prompt.click()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.type('Summarise the news.')
  await page.getByRole('button', { name: 'Create task' }).click()
  await expect(page).toHaveURL(/\/tasks\/summarise-feed/)
  await expect(page.getByRole('heading', { level: 1, name: 'Summarise feed' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Revision 1' })).toBeVisible()
  await expectGoodPage(page)

  // A change is a new revision, with a note.
  await page.getByRole('tab', { name: 'General' }).click()
  await page.getByLabel('Description').fill('The morning news in five lines.')
  await expect(page.getByText('Unsaved changes')).toBeVisible()
  await page.getByLabel('What changed').fill('Describe it')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByRole('link', { name: 'Revision 2' })).toBeVisible()
  await expect(page.getByText('Unsaved changes')).toBeHidden()

  // History compares revisions and restores an old one as a new revision.
  await page.getByRole('link', { name: 'History' }).click()
  await expect(page.getByRole('list', { name: 'Revisions' }).getByText('Describe it')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Changes from revision 1 to 2' })).toContainText('The morning news in five lines.')
  await expectGoodPage(page)
  await page.getByRole('button', { name: 'Restore revision 1' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByRole('list', { name: 'Revisions' }).getByText('Restored revision 1')).toBeVisible()
  await page.goto('/tasks/summarise-feed')
  await expect(page.getByRole('link', { name: 'Revision 3' })).toBeVisible()
  await expect(page.getByLabel('Description')).toHaveValue('')
})
