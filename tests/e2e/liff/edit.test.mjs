// [F34-57] Direct editing of meals and workouts on the records tab: the form sends the version it was shown, the status line says
// what really happened for 200 / 409 / 400 / 404, and a 409 reloads the list and drops the draft.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { after, before, test } from "node:test";
import { waitFor } from "./lib/cdp.mjs";
import { repoRoot, startEnv } from "./lib/harness.mjs";

let env;

before(async () => {
  env = await startEnv();
});

after(async () => {
  await env?.stop();
});

const DAY = JSON.parse(readFileSync(join(repoRoot, "internal/liff/testdata/day.json"), "utf8"));
const MEAL = DAY.meals[0];
const WORKOUT = DAY.workouts[0];

const STALE_RECORD_TEXT = "這筆剛在其他地方被修改，已重新載入，請再編輯一次";
const GONE_RECORD_TEXT = "這筆已經不存在，已重新載入";

async function withPage(body) {
  const page = await env.newPage();
  try {
    await body(page);
  } finally {
    await page.close();
  }
}

async function calls(method, pathPrefix) {
  return (await env.server.state()).calls.filter((c) => c.method === method && c.path.startsWith(pathPrefix));
}

// Open the edit form of the first row of a list the way a user does: press its "編輯" button.
// [F34-57] 修改單 fix/r3/ci-e2e-t22-flake：剛打開頁面時清單可能再畫一次（回前景重載），點到被換掉的舊按鈕時表單開在已移除的 li 裡
// （CI 偶發：T22 5 秒等不到表單，同 SHA 重跑綠）. 表單不在才重點，最多 3 次；三次都沒開照樣紅（表單真的開不了不會被吞掉）.
async function openForm(page, listId, row = "") {
  await page.waitFor(`!!document.querySelector("#${listId} li${row} .edit-toggle")`, { describe: `an edit button in #${listId}` });
  const formOpen = `!!document.querySelector("#${listId} li${row} .edit-form")`;
  for (let attempt = 1; ; attempt++) {
    await page.click(`#${listId} li${row} .edit-toggle`);
    try {
      await page.waitFor(formOpen, { describe: `the edit form in #${listId}`, timeout: attempt < 3 ? 2000 : 5000 });
      return;
    } catch (err) {
      if (attempt >= 3) throw err;
    }
  }
}

// Type into the n-th input of the first meal item row; the input event runs the page's own macro scaling.
function setMealInput(page, index, value) {
  return page.eval(`(() => {
    const input = document.querySelector("#meal-list li .edit-form .edit-row").querySelectorAll("input")[${index}];
    input.value = ${JSON.stringify(String(value))};
    input.dispatchEvent(new Event("input", { bubbles: true }));
  })()`);
}

const MEAL_NAME = 0;
const MEAL_CALORIES = 2;

function submitForm(page, listId) {
  return page.click(`#${listId} li .edit-form button[type="submit"]`);
}

function statusText(page) {
  return page.eval(`document.getElementById("status").textContent`);
}

// [F39-10] The edit-form tests below (T16-T27a) each have a behaviour-level mutation key in controls.json (mutation:F39-10-*),
// so their checks are proven to go red when the behaviour they guard breaks, not only when the edit button is missing.
test("T16 meal edit form sends the viewed version and the edited item [F34-57]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    const dayBefore = (await calls("GET", "/day")).length;
    await openForm(page, "meal-list");
    await setMealInput(page, MEAL_CALORIES, 480);
    await submitForm(page, "meal-list");
    await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the PUT" });

    const puts = await calls("PUT", "/meals/");
    assert.equal(puts.length, 1, `expected one PUT /meals/, got ${JSON.stringify(puts)}`);
    assert.equal(puts[0].path, `/meals/${MEAL.id}`, "the PUT goes to the meal that was edited");
    const body = JSON.parse(puts[0].body);
    assert.deepEqual(Object.keys(body).sort(), ["items", "version"], `the body carries only version and items, got ${puts[0].body}`);
    assert.equal(body.version, MEAL.version, `the body must carry the version the page was shown (${MEAL.version}), got ${body.version}`);
    assert.equal(body.items.length, MEAL.items.length, "every item is sent");
    const first = MEAL.items[0];
    assert.equal(body.items[0].calories, 480, "the edited calories are sent");
    assert.deepEqual(Object.keys(body.items[0]).sort(), ["calories", "carbs_g", "fat_g", "name", "portion", "protein_g"]);
    const ratio = (g) => Math.round(((g * 480) / first.calories) * 10) / 10;
    assert.equal(body.items[0].protein_g, ratio(first.protein_g), "protein follows the calorie change");
    assert.equal(body.items[0].carbs_g, ratio(first.carbs_g), "carbs follow the calorie change");
    assert.equal(body.items[0].fat_g, ratio(first.fat_g), "fat follows the calorie change");
    assert.deepEqual(body.items[1], { name: MEAL.items[1].name, portion: MEAL.items[1].portion, calories: MEAL.items[1].calories, protein_g: MEAL.items[1].protein_g, carbs_g: MEAL.items[1].carbs_g, fat_g: MEAL.items[1].fat_g }, "an untouched item goes back as it was");
    await page.waitFor(`document.querySelector("#meal-list li .edit-form") === null`, { describe: "the form closed after the reload" });
    assert.equal((await calls("GET", "/day")).length, dayBefore + 1, "the list is reloaded once after the save");
  });
});

// Each failure answer must put its own sentence on the status line or in the form, and 409 / 404 must reload the list.
async function failedSave(status) {
  const result = {};
  await withPage(async (page) => {
    await page.openApp();
    const dayBefore = (await calls("GET", "/day")).length;
    await openForm(page, "meal-list");
    await setMealInput(page, MEAL_NAME, "改過的名字");
    await env.server.fail("/meals/", "PUT", status);
    await submitForm(page, "meal-list");
    await page.waitFor(
      `document.getElementById("status").textContent !== "" || (document.querySelector("#meal-list .edit-error") && !document.querySelector("#meal-list .edit-error").hidden)`,
      { describe: `a visible answer to the ${status}` },
    );
    await page.settle();
    Object.assign(result, await page.eval(`({
      status: document.getElementById("status").textContent,
      formOpen: document.querySelector("#meal-list li .edit-form") !== null,
      formError: document.querySelector("#meal-list .edit-error") ? document.querySelector("#meal-list .edit-error").textContent : "",
    })`));
    result.dayReloads = (await calls("GET", "/day")).length - dayBefore;
  });
  return result;
}

test("T17 a 409 on save says the record changed, reloads the list and drops the draft [F34-57]", async () => {
  const r = await failedSave(409);
  assert.equal(r.status, STALE_RECORD_TEXT, `409 status text, got "${r.status}"`);
  assert.equal(r.formOpen, false, "the form closes on a 409 (the draft is not kept)");
  assert.equal(r.dayReloads, 1, "a 409 reloads the list");
});

test("T17b a 400 on save keeps the form and shows the ranges in it [F34-57]", async () => {
  const r = await failedSave(400);
  assert.equal(r.formOpen, true, "the form stays open on a 400");
  assert.ok(r.formError.includes("熱量 0～3000"), `the form error must show the calorie range, got "${r.formError}"`);
  assert.ok(r.formError.includes("份量 30 字內"), `the form error must show the portion range, got "${r.formError}"`);
  assert.equal(r.dayReloads, 0, "a 400 does not reload");
});

test("T17c a 404 on save says the record is gone and reloads the list [F34-57]", async () => {
  const r = await failedSave(404);
  assert.equal(r.status, GONE_RECORD_TEXT, `404 status text, got "${r.status}"`);
  assert.equal(r.formOpen, false, "the form closes on a 404");
  assert.equal(r.dayReloads, 1, "a 404 reloads the list");
});

test("T19 workout edit form sends version and the four editable fields [F34-57]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await openForm(page, "workout-list");
    await page.eval(`(() => {
      const inputs = document.querySelector("#workout-list li .edit-form").querySelectorAll("input");
      inputs[0].value = "60"; // duration
      inputs[1].value = "7"; // distance
      inputs[2].value = "400"; // calories
    })()`);
    await submitForm(page, "workout-list");
    await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the PUT" });

    const puts = await calls("PUT", "/workouts/");
    assert.equal(puts.length, 1, `expected one PUT /workouts/, got ${JSON.stringify(puts)}`);
    assert.equal(puts[0].path, `/workouts/${WORKOUT.id}`, "the PUT goes to the workout that was edited");
    const body = JSON.parse(puts[0].body);
    assert.deepEqual(Object.keys(body).sort(), ["activity", "calories", "distanceKm", "durationMin", "version"], `unexpected body ${puts[0].body}`);
    assert.equal(body.version, WORKOUT.version, `the body must carry the version the page was shown (${WORKOUT.version}), got ${body.version}`);
    assert.equal(body.activity, WORKOUT.activity, "the activity is sent as shown");
    assert.equal(body.durationMin, 60);
    assert.equal(body.distanceKm, 7);
    assert.equal(body.calories, 400);
    assert.equal(await statusText(page), "已儲存");
  });
});

// [F34-57] The remaining error branches of submitEdit, for both forms: the sentence the user reads is checked character for
// character (the expected text comes from the app's wording and the spec, not from running the page), and a 404 must really reload.
const SAVE_FAILED_RANGE_PREFIX = "儲存失敗，請確認欄位範圍：";
const SAVE_FAILED_LATER = "儲存失敗，請稍後再試";
const MEAL_RANGE_TEXT = "名稱 1～30 字、份量 30 字內、熱量 0～3000、蛋白質／碳水／脂肪 0～500、至少留一個品項、名稱與份量不可含網址";
const WORKOUT_RANGE_TEXT = "活動 1～20 字、時間 1～1440 分鐘、距離 0～500 公里、熱量 1～10000";

const FORMS = {
  meal: { list: "meal-list", prefix: "/meals/", range: MEAL_RANGE_TEXT, edit: (page) => setMealInput(page, MEAL_NAME, "改過的名字") },
  workout: {
    list: "workout-list",
    prefix: "/workouts/",
    range: WORKOUT_RANGE_TEXT,
    edit: (page) => page.eval(`(() => {
      const input = document.querySelector("#workout-list li .edit-form").querySelectorAll("input")[0];
      input.value = "61";
      input.dispatchEvent(new Event("input", { bubbles: true }));
    })()`),
  },
};

async function failedFormSave(kind, status) {
  const form = FORMS[kind];
  const result = {};
  await withPage(async (page) => {
    await page.openApp();
    const dayBefore = (await calls("GET", "/day")).length;
    await openForm(page, form.list);
    await form.edit(page);
    await env.server.fail(form.prefix, "PUT", status);
    await submitForm(page, form.list);
    await page.waitFor(
      `document.getElementById("status").textContent !== "" || (document.querySelector("#${form.list} .edit-error") && !document.querySelector("#${form.list} .edit-error").hidden)`,
      { describe: `a visible answer to the ${status}` },
    );
    await page.settle();
    Object.assign(result, await page.eval(`({
      status: document.getElementById("status").textContent,
      formOpen: document.querySelector("#${form.list} li .edit-form") !== null,
      formError: document.querySelector("#${form.list} .edit-error") ? document.querySelector("#${form.list} .edit-error").textContent : "",
      saveDisabled: document.querySelector("#${form.list} li .edit-form button[type=submit]")?.disabled ?? null,
    })`));
    result.dayReloads = (await calls("GET", "/day")).length - dayBefore;
  });
  return result;
}

for (const kind of ["meal", "workout"]) {
  test(`T17d ${kind} form: a 404 on save says the record is gone and reloads the list [F34-57]`, async () => {
    const r = await failedFormSave(kind, 404);
    assert.equal(r.status, GONE_RECORD_TEXT, `404 status text, got "${r.status}"`);
    assert.equal(r.formOpen, false, "the form closes on a 404");
    assert.equal(r.dayReloads, 1, "a 404 reloads the list exactly once");
  });

  test(`T17e ${kind} form: a 400 on save shows the range sentence inside the form and does not reload [F34-57]`, async () => {
    const r = await failedFormSave(kind, 400);
    assert.equal(r.formError, SAVE_FAILED_RANGE_PREFIX + FORMS[kind].range, `400 form error text, got "${r.formError}"`);
    assert.equal(r.formOpen, true, "the form stays open on a 400");
    assert.equal(r.saveDisabled, false, "the save button is usable again after a 400");
    assert.equal(r.dayReloads, 0, "a 400 does not reload");
  });

  test(`T17f ${kind} form: a 500 on save says to try again later inside the form and does not reload [F34-57]`, async () => {
    const r = await failedFormSave(kind, 500);
    assert.equal(r.formError, SAVE_FAILED_LATER, `500 form error text, got "${r.formError}"`);
    assert.equal(r.formOpen, true, "the form stays open on a 500");
    assert.equal(r.saveDisabled, false, "the save button is usable again after a 500");
    assert.equal(r.dayReloads, 0, "a 500 does not reload");
    assert.equal(r.status, "", "a failed save must not put 已儲存 or anything else on the status line");
  });
}

// [F34-57] The edit forms must fit the phone window: no sideways scroll, the cancel button inside the window (QA34-01).
for (const width of [320, 390]) {
  for (const kind of ["meal", "workout"]) {
    test(`T20 the ${kind} edit form fits a ${width}px wide window [F34-57]`, async () => {
      await withPage(async (page) => {
        await page.session.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: false });
        await page.openApp();
        await page.click('.tab[data-tab="records"]'); // the lists sit in a hidden panel on the default tab: measure where the user sees them
        await openForm(page, FORMS[kind].list);
        const m = await page.eval(`(() => {
          const cancel = document.querySelector("#${FORMS[kind].list} li .edit-form .edit-cancel").getBoundingClientRect();
          return { scrollWidth: document.documentElement.scrollWidth, innerWidth: window.innerWidth, cancelRight: cancel.right };
        })()`);
        assert.ok(m.scrollWidth <= m.innerWidth, `${kind} form at ${width}px: scrollWidth ${m.scrollWidth} > innerWidth ${m.innerWidth}`);
        assert.ok(m.cancelRight <= m.innerWidth, `${kind} form at ${width}px: the cancel button's right edge ${m.cancelRight} is past innerWidth ${m.innerWidth}`);
      });
    });
  }
}

// [F34-57] The result of a save (已儲存 / 409 / 404) must be where the user can see it, also after scrolling down to the list:
// the status line is inside the window and holds the focus, so a screen reader reads it too (QA34-02 / FE34-R1-03).
for (const outcome of [
  { name: "saved", status: null, text: "已儲存" },
  { name: "409", status: 409, text: STALE_RECORD_TEXT },
  { name: "404", status: 404, text: GONE_RECORD_TEXT },
]) {
  test(`T21 a ${outcome.name} result on save is visible and focused after scrolling to the list [F34-57]`, async () => {
    await withPage(async (page) => {
      await page.session.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 500, deviceScaleFactor: 1, mobile: false });
      await page.openApp();
      await page.click('.tab[data-tab="records"]');
      await openForm(page, "meal-list");
      await page.eval(`(() => {
        const pad = document.createElement("div");
        pad.style.height = "1500px"; // the page must be taller than the window so the header status can be out of view
        document.body.append(pad);
        document.querySelector("#meal-list li .edit-form").scrollIntoView({ block: "end" });
        window.scrollTo(0, document.documentElement.scrollHeight);
      })()`);
      assert.ok((await page.eval("window.scrollY")) > 300, "precondition: the page is scrolled down, away from the header");
      if (outcome.status) await env.server.fail("/meals/", "PUT", outcome.status);
      await submitForm(page, "meal-list");
      await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(outcome.text)}`, { describe: `status ${outcome.text}` });
      await page.settle();
      const m = await page.eval(`(() => {
        const s = document.getElementById("status");
        const r = s.getBoundingClientRect();
        return { text: s.textContent, top: r.top, bottom: r.bottom, headerBottom: document.querySelector(".top").getBoundingClientRect().bottom, hit: (() => { const el = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2); return !!el && (el === s || s.contains(el)); })(), innerHeight: window.innerHeight, active: document.activeElement && document.activeElement.id };
      })()`);
      assert.equal(m.text, outcome.text);
      assert.ok(m.top >= 0 && m.bottom <= m.innerHeight, `the ${outcome.name} status line is outside the window: top ${m.top}, bottom ${m.bottom}, innerHeight ${m.innerHeight}`);
      assert.ok(m.top >= m.headerBottom, `the ${outcome.name} status line: it sits under the sticky header (top ${m.top} < header bottom ${m.headerBottom})`);
      assert.ok(m.hit, `the ${outcome.name} status line: something else covers its centre point`);
      assert.equal(m.active, "status", `the focus must be on #status after a ${outcome.name} result, got "${m.active}"`);
    });
  });
}

// [F34-57] One form sends one PUT until its answer is back, however the submit event arrives (requestSubmit, Enter key); after a
// failure that leaves the form open the next save goes out again (QA34-03).
for (const kind of ["meal", "workout"]) {
  test(`T22 the ${kind} edit form sends one PUT while the first is in flight, and again after a 500 [F34-57]`, async () => {
    const form = FORMS[kind];
    await withPage(async (page) => {
      await page.openApp();
      await openForm(page, form.list);
      await form.edit(page);
      const submitThree = () => page.eval(`(() => {
        const f = document.querySelector("#${form.list} li .edit-form");
        f.requestSubmit(); f.requestSubmit(); f.requestSubmit();
      })()`);
      const puts = async () => (await calls("PUT", form.prefix)).length;

      await env.server.delay(form.prefix, "PUT", { ms: 2000 });
      await submitThree();
      await page.settle();
      assert.equal(await puts(), 1, `three submits while the first PUT is in flight must send one PUT, sent ${await puts()}`);
      await env.server.release();
      await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the held PUT" });

      // 500 leaves the form open and must unlock it: a second save goes out.
      await openForm(page, form.list);
      await form.edit(page);
      await env.server.fail(form.prefix, "PUT", 500);
      const before = await puts();
      await submitThree();
      await page.waitFor(`document.querySelector("#${form.list} .edit-error") && !document.querySelector("#${form.list} .edit-error").hidden`, { describe: "the 500 error in the form" });
      assert.equal(await puts(), before + 1, "the failed save sent exactly one PUT");
      await env.server.clear();
      await page.eval(`document.querySelector("#${form.list} li .edit-form").requestSubmit()`);
      // the status line still reads 已儲存 from the first save, so wait for the second PUT itself
      await waitFor(async () => (await puts()) === before + 2, { describe: "the retry PUT after a 500" });
      assert.equal(await puts(), before + 2, "after a 500 the next save is sent again (the busy flag was reset)");
    });
  });
}

// [F34-57] Coming back to the page (foreground reload) must not throw away an open edit form and what was typed in it (FE34-R1-02);
// the rest of the page does reload, and a save still closes the form as before.
for (const kind of ["meal", "workout"]) {
  test(`T23 a foreground reload keeps the open ${kind} edit form and its typed value [F34-57]`, async () => {
    const form = FORMS[kind];
    await withPage(async (page) => {
      await page.openApp();
      await page.click('.tab[data-tab="records"]');
      await openForm(page, form.list);
      await form.edit(page);
      const typed = await page.eval(`document.querySelector("#${form.list} li .edit-form input").value`);
      const dayBefore = (await calls("GET", "/day")).length;
      // The harness freezes Date.now, which would hold the 5 s throttle shut: move the clock past it, then come back to the page.
      await page.eval(`(() => { const t = Date.now(); Date.now = () => t + 10000; })()`);
      await page.eval(`document.dispatchEvent(new Event("visibilitychange"))`); // visibilityState is "visible" in this browser
      await waitFor(async () => (await calls("GET", "/day")).length > dayBefore, { describe: "the foreground reload fetched /day again" });
      await page.settle();
      const after = await page.eval(`(() => {
        const input = document.querySelector("#${form.list} li .edit-form input");
        return { open: !!input, value: input ? input.value : null };
      })()`);
      assert.equal(after.open, true, "the foreground reload threw the open edit form away");
      assert.equal(after.value, typed, `the typed value must survive the reload, got "${after.value}" want "${typed}"`);
    });
  });
}

// [F34-57] The server refuses a URL in a meal item's name or portion, so the meal range sentence must say so; the workout form has
// no URL rule and its sentence stays as it was (FE34-R1-04).
test("T24 the meal 400 sentence names the URL rule, the workout one does not [F34-57]", async () => {
  const meal = await failedFormSave("meal", 400);
  assert.ok(meal.formError.includes("名稱與份量不可含網址"), `the meal form error must say names and portions cannot hold a URL, got "${meal.formError}"`);
  const workout = await failedFormSave("workout", 400);
  assert.ok(!workout.formError.includes("網址"), `the workout form has no URL rule, got "${workout.formError}"`);
});

// [F34-57] Keyboard and screen reader users: opening the form puts the focus on its first field, cancelling or collapsing it puts the
// focus back on that row's 編輯 button, and every field points at the form's error line with aria-describedby (FE34-R1-05).
for (const kind of ["meal", "workout"]) {
  const list = FORMS[kind].list;
  test(`T25 the ${kind} edit form moves the focus in and back out and links its fields to the error line [F34-57]`, async () => {
    await withPage(async (page) => {
      await page.openApp();
      await page.click('.tab[data-tab="records"]');
      await openForm(page, list);
      const opened = await page.eval(`(() => {
        const form = document.querySelector("#${list} li .edit-form");
        const first = form.querySelector("input, select");
        const err = form.querySelector(".edit-error");
        const fields = [...form.querySelectorAll("input, select")];
        const row = form.closest("li");
        const toggle = row.querySelector(".edit-toggle");
        return {
          formIsActive: document.activeElement === form,
          formLabel: form.getAttribute("aria-label"),
          toggleLabel: toggle ? toggle.getAttribute("aria-label") : null,
          active: document.activeElement ? document.activeElement.tagName : "none",
          errId: err.id,
          unlinked: fields.filter((f) => !err.id || f.getAttribute("aria-describedby") !== err.id).length,
          fields: fields.length,
        };
      })()`);
      // user decision 7ec908ae: the focus lands on the form itself (no keyboard pops up on a phone); the first Tab reaches the first field.
      assert.equal(opened.formIsActive, true, `after opening, the focus must be on the form itself, it is on <${opened.active}>`);
      // FE34-R3-01: the focused form names what is being edited, the same words as its row's edit button.
      assert.ok(opened.toggleLabel && opened.toggleLabel.startsWith("編輯 "), `the edit button label is "${opened.toggleLabel}"`);
      assert.equal(opened.formLabel, opened.toggleLabel, `the form's aria-label must name the record being edited, got "${opened.formLabel}"`);
      await page.key("Tab");
      const tabbed = await page.eval(`(() => {
        const form = document.querySelector("#${list} li .edit-form");
        return document.activeElement === form.querySelector("input, select");
      })()`);
      assert.equal(tabbed, true, "one Tab from the form must reach its first field");
      assert.ok(opened.errId, "the error line needs an id for aria-describedby");
      assert.equal(opened.unlinked, 0, `${opened.unlinked} of ${opened.fields} fields have no aria-describedby pointing at #${opened.errId}`);

      await page.click(`#${list} li .edit-form .edit-cancel`);
      const cancelled = await page.eval(`(() => ({
        formGone: document.querySelector("#${list} li .edit-form") === null,
        onToggle: document.activeElement === document.querySelector("#${list} li .edit-toggle"),
        active: document.activeElement ? document.activeElement.tagName + "." + document.activeElement.className : "none",
      }))()`);
      assert.equal(cancelled.formGone, true, "cancel closes the form");
      assert.equal(cancelled.onToggle, true, `after cancel the focus must be on the row's 編輯 button, it is on ${cancelled.active}`);

      // 收起 (the same button while the form is open) goes through the same close path.
      await openForm(page, list);
      await page.click(`#${list} li .edit-toggle`);
      const collapsed = await page.eval(`(() => ({
        formGone: document.querySelector("#${list} li .edit-form") === null,
        onToggle: document.activeElement === document.querySelector("#${list} li .edit-toggle"),
      }))()`);
      assert.equal(collapsed.formGone, true, "收起 closes the form");
      assert.equal(collapsed.onToggle, true, "after 收起 the focus stays on the 編輯 button");
    });
  });
}

// [F34-57] The same rule as T21 for the other actions fired from a record row: a failed delete and a refused scale change must show
// their message inside the window and hold the focus, also when the user scrolled down to the list (QA34-02, P3).
async function scrollToListAnd(page, act) {
  await page.session.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 500, deviceScaleFactor: 1, mobile: false });
  await page.openApp();
  await page.click('.tab[data-tab="records"]');
  await page.eval(`(() => {
    window.confirm = () => true;
    const pad = document.createElement("div");
    pad.style.height = "1500px";
    document.body.append(pad);
    document.querySelector("#meal-list li").scrollIntoView({ block: "end" });
    window.scrollTo(0, document.documentElement.scrollHeight);
  })()`);
  assert.ok((await page.eval("window.scrollY")) > 300, "precondition: the page is scrolled down, away from the header");
  await act();
}

async function statusSeen(page, text) {
  await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(text)}`, { describe: `status ${text}` });
  await page.settle();
  return page.eval(`(() => {
    const s = document.getElementById("status");
    const r = s.getBoundingClientRect();
    return { top: r.top, bottom: r.bottom, headerBottom: document.querySelector(".top").getBoundingClientRect().bottom, hit: (() => { const el = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2); return !!el && (el === s || s.contains(el)); })(), innerHeight: window.innerHeight, active: document.activeElement && document.activeElement.id };
  })()`);
}

test("T26a a failed delete shows 刪除失敗 inside the window and focuses it after scrolling to the list [F34-57]", async () => {
  await withPage(async (page) => {
    await scrollToListAnd(page, async () => {
      await env.server.fail("/meals/", "DELETE", 500);
      await page.eval(`document.querySelector("#meal-list li button").click()`);
    });
    const m = await statusSeen(page, "刪除失敗，請稍後再試");
    assert.ok(m.top >= 0 && m.bottom <= m.innerHeight, `the delete failure is outside the window: top ${m.top}, bottom ${m.bottom}, innerHeight ${m.innerHeight}`);
    assert.ok(m.top >= m.headerBottom, `the delete failure: it sits under the sticky header (top ${m.top} < header bottom ${m.headerBottom})`);
    assert.ok(m.hit, `the delete failure: something else covers its centre point`);
    assert.equal(m.active, "status", `the focus must be on #status, got "${m.active}"`);
  });
});

test("T26b a 409 on a scale change shows its sentence inside the window and focuses it after scrolling to the list [F34-57]", async () => {
  await withPage(async (page) => {
    await scrollToListAnd(page, async () => {
      await env.server.fail("/meals/", "PATCH", 409);
      await page.eval(`(() => {
        const select = document.querySelector("#meal-list li .scale select");
        select.value = "1.5";
        select.dispatchEvent(new Event("change", { bubbles: true }));
      })()`);
    });
    const m = await statusSeen(page, "這筆剛在其他地方被修改，已重新載入，請再選一次份量");
    assert.ok(m.top >= 0 && m.bottom <= m.innerHeight, `the scale 409 sentence is outside the window: top ${m.top}, bottom ${m.bottom}, innerHeight ${m.innerHeight}`);
    assert.ok(m.top >= m.headerBottom, `the scale 409 sentence: it sits under the sticky header (top ${m.top} < header bottom ${m.headerBottom})`);
    assert.ok(m.hit, `the scale 409 sentence: something else covers its centre point`);
    assert.equal(m.active, "status", `the focus must be on #status, got "${m.active}"`);
  });
});

// [F34-57] A successful action from the list must not leave the previous action's message on the status line to be read as its result
// (QA34-R2-01): the list changing is the feedback, the status line is cleared.
async function dayLoads() {
  return (await calls("GET", "/day")).length;
}

test("T27a a successful delete clears the 已儲存 left by an earlier edit [F34-57]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await openForm(page, "meal-list");
    await setMealInput(page, MEAL_NAME, "改過的名字");
    await submitForm(page, "meal-list");
    await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the edit" });
    await page.waitFor(`document.querySelectorAll("#meal-list li").length >= 2 && document.querySelector("#meal-list li .edit-form") === null`, { describe: "the list reloaded after the edit" });
    const before = await dayLoads();
    await page.eval(`document.querySelectorAll("#meal-list li")[1].querySelector("button").click()`); // the second row's delete button
    await waitFor(async () => (await dayLoads()) > before, { describe: "the list reloaded after the delete" });
    await page.settle();
    const s = await page.eval(`({ text: document.getElementById("status").textContent, hidden: document.getElementById("status").hidden })`);
    assert.ok(s.hidden && s.text === "", `a successful delete must clear the status line, it still says "${s.text}" (hidden=${s.hidden})`);
  });
});

test("T27b a successful scale change clears the 409 sentence left by an earlier try [F34-57]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    const change = () => page.eval(`(() => {
      const select = document.querySelector("#meal-list li .scale select");
      select.value = "1.5";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    })()`);
    await env.server.fail("/meals/", "PATCH", 409);
    await change();
    await page.waitFor(`document.getElementById("status").textContent === "這筆剛在其他地方被修改，已重新載入，請再選一次份量"`, { describe: "the 409 sentence" });
    await waitFor(async () => !(await page.eval(`document.querySelector("#meal-list li .scale select").disabled`)), { describe: "the list reloaded after the 409" });
    await env.server.clear();
    const before = await dayLoads();
    await change();
    await waitFor(async () => (await dayLoads()) > before, { describe: "the list reloaded after the scale change" });
    await page.settle();
    const s = await page.eval(`({ text: document.getElementById("status").textContent, hidden: document.getElementById("status").hidden })`);
    assert.ok(s.hidden && s.text === "", `a successful scale change must clear the status line, it still says "${s.text}" (hidden=${s.hidden})`);
  });
});

// [F37-13] An action that succeeded on the server but whose reload failed says so: the status line names the action as done, it
// does not read like the action failed. Each of the four sites has its own sentence, the 409 / 404 / 410 branches keep 「讀取失敗」.
const RELOAD_DELETE = "已刪除，但重新載入失敗，請稍後再試";
const RELOAD_SCALE = "已更新份量，但重新載入失敗，請稍後再試";
const RELOAD_SAVED = "已儲存，但重新載入失敗，請稍後再試";

function statusView(page) {
  return page.eval(`(() => {
    const s = document.getElementById("status");
    return { text: s.textContent, hidden: s.hidden, role: s.getAttribute("role"), active: document.activeElement && document.activeElement.id };
  })()`);
}

async function waitStatus(page, text) {
  await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(text)}`, { describe: `status "${text}" after the action succeeded and the reload failed` });
  await page.settle();
  return statusView(page);
}

test("T31 a deleted record whose reload fails says it was deleted, and retry reloads [F37-13]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await env.server.fail("/day", "GET", 500);
    await page.click("#meal-list li button");
    const s = await waitStatus(page, RELOAD_DELETE);
    assert.equal(s.hidden, false, "the status line is hidden");
    assert.equal(s.role, "alert", "the status line is not an alert");
    assert.equal(s.active, "status", `the focus must be on #status, got "${s.active}"`);
    assert.ok((await page.text("#records-error")).includes("重試"), "the records error box lost its 重試 link");
    assert.ok((await page.text("#records-error")).includes("讀取失敗，請稍後再試"), "the records error box does not say the read failed");
    assert.equal(await page.eval(`document.querySelector("#meal-list li button").disabled`), true, "the deleted row's button must stay disabled");
    assert.equal((await calls("DELETE", "/meals/")).length, 1, "the delete was not sent exactly once");

    await env.server.clear();
    const dayBefore = (await calls("GET", "/day")).length;
    await page.click("#records-error button");
    await page.waitFor(`document.getElementById("records-error").hidden`, { describe: "the records error box hidden after 重試" });
    assert.ok((await calls("GET", "/day")).length > dayBefore, "重試 did not reload the day");
  });

  // Negative: when the DELETE itself fails the text stays 刪除失敗 and the new sentence never appears.
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await env.server.fail("/meals/", "DELETE", 500);
    await page.click("#meal-list li button");
    const s = await waitStatus(page, "刪除失敗，請稍後再試");
    assert.ok(!s.text.includes("已刪除"), `a failed delete said it was deleted: "${s.text}"`);
  });
});

test("T32 a scaled record whose reload fails says the portion was updated [F37-13]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await env.server.fail("/day", "GET", 500);
    await page.eval(`(() => {
      const select = document.querySelector("#meal-list li .scale select");
      select.value = "1.5";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    })()`);
    const s = await waitStatus(page, RELOAD_SCALE);
    assert.equal(s.hidden, false, "the status line is hidden");
    assert.equal(s.role, "alert", "the status line is not an alert");
    assert.equal(await page.eval(`document.querySelector("#meal-list li .scale select").disabled`), false, "the select must be usable again");
    assert.equal(await page.eval(`document.querySelector("#meal-list li .scale select").value`), "1.5", "the select went back to the old value");
  });
});

test("T33 an edited record whose reload fails says it was saved [F37-13]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await openForm(page, "meal-list");
    await setMealInput(page, MEAL_CALORIES, 480);
    await env.server.fail("/day", "GET", 500);
    // [F39-12] Hold the reload GET /day: the success path already put the focus on #status ("已儲存"), so the focus is moved away
    // while the reload is held, and only the reload-failed message itself can bring it back.
    await env.server.delay("/day", "GET", { late: false });
    await submitForm(page, "meal-list");
    try {
      await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the PUT" });
      await env.server.waitHeld(1); // 「已儲存」is written synchronously, the reload GET /day arrives a step later: wait until it is held
      await page.eval(`document.activeElement.blur()`);
    } finally {
      await env.server.release(); // a red step must not leave the held GET behind for the next test
    }
    const s = await waitStatus(page, RELOAD_SAVED);
    assert.equal(s.hidden, false, "the status line is hidden");
    assert.equal(s.role, "alert", "the saved-but-reload-failed status is not an alert");
    assert.equal(s.active, "status", `the edited-record saved-but-reload-failed focus must be on #status, got "${s.active}"`);
    assert.equal((await calls("PUT", "/meals/")).length, 1, "the edit was not sent exactly once");
  });
});

test("T34 a saved profile whose reload fails says it was saved [F37-13]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="settings"]');
    await env.server.fail("/day", "GET", 500);
    await page.eval(`(() => {
      const f = document.getElementById("profile-form");
      f.weightKg.value = "71"; f.heightCm.value = "175"; f.age.value = "30";
      f.querySelector('input[name="sex"][value="male"]').checked = true;
      f.requestSubmit();
    })()`);
    const s = await waitStatus(page, RELOAD_SAVED);
    assert.equal(s.hidden, false, "the status line is hidden");
    // [F39-08] the profile success path uses showStatus (no focus move), so the focus assert is meaningful here.
    assert.equal(s.role, "alert", "the profile saved-but-reload-failed status is not an alert");
    assert.equal(s.active, "status", `the profile saved-but-reload-failed focus must be on #status, got "${s.active}"`);
    assert.equal((await calls("PUT", "/profile")).length, 1, "the profile was not sent exactly once");
  });
});

// [F39-11] A 409 / 404 on save reloads the list; when that reload fails, "讀取失敗" is the last thing the user sees, so it must be read
// out (role=alert) and hold the focus like every other final result. The reload GET /day is held while the focus is moved away,
// so only the 讀取失敗 message itself can bring the focus back (the 409 / 404 notice before it already focused #status).
const RELOAD_READ_FAILED = "讀取失敗，請稍後再試";

async function readFailedAfterRefusedSave(kind, status) {
  const form = FORMS[kind];
  const notice = status === 409 ? STALE_RECORD_TEXT : GONE_RECORD_TEXT;
  let view;
  await withPage(async (page) => {
    await page.openApp();
    await openForm(page, form.list);
    await form.edit(page);
    await env.server.fail(form.prefix, "PUT", status);
    await env.server.fail("/day", "GET", 500);
    await env.server.delay("/day", "GET", { late: false });
    await submitForm(page, form.list);
    try {
      await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(notice)}`, { describe: `status ${notice} after the ${status}` });
      await env.server.waitHeld(1);
      await page.eval(`document.activeElement.blur()`);
    } finally {
      await env.server.release(); // a red step must not leave the held GET behind for the next test
    }
    view = await waitStatus(page, RELOAD_READ_FAILED);
  });
  return view;
}

for (const kind of ["meal", "workout"]) {
  test(`T35 ${kind} form: a 409 on save whose reload fails ends on 讀取失敗, read out and focused [F39-11]`, async () => {
    const s = await readFailedAfterRefusedSave(kind, 409);
    assert.equal(s.text, RELOAD_READ_FAILED, `409 then reload failure: the last status text, got "${s.text}"`);
    assert.equal(s.role, "alert", "the 409 reload-failed status is not an alert");
    assert.equal(s.active, "status", `the 409 reload-failed focus must be on #status, got "${s.active}"`);
  });

  test(`T36 ${kind} form: a 404 on save whose reload fails ends on 讀取失敗, read out and focused [F39-11]`, async () => {
    const s = await readFailedAfterRefusedSave(kind, 404);
    assert.equal(s.text, RELOAD_READ_FAILED, `404 then reload failure: the last status text, got "${s.text}"`);
    assert.equal(s.role, "alert", "the 404 reload-failed status is not an alert");
    assert.equal(s.active, "status", `the 404 reload-failed focus must be on #status, got "${s.active}"`);
  });
}

// [F40-15] A failed profile save is announced like every other failed mutation: role=alert, focus on #status. The profile form is
// filled and submitted the way T34 does; fail() injects the PUT answer (and optionally the error code), so each branch of the save
// catch has its own test and its own mutation key.
const PROFILE_SAVE_TEXT = "儲存失敗，請稍後再試";
const PROFILE_400_TEXT = "儲存失敗，請確認數值是否合理";
const PROFILE_410_TEXT = "你的資料已經刪除，這筆沒有儲存";
const PROFILE_5002_TEXT = "部分資料刪除失敗，請稍後再試一次";

async function openSettings(page) {
  await page.openApp();
  await page.click('.tab[data-tab="settings"]');
}

function submitProfile(page) {
  return page.eval(`(() => {
    const f = document.getElementById("profile-form");
    f.weightKg.value = "71"; f.heightCm.value = "175"; f.age.value = "30";
    f.querySelector('input[name="sex"][value="male"]').checked = true;
    f.requestSubmit();
  })()`);
}

// Wait until any failure text is on the status line (not a fixed text, so a wrong text is reported by its own assertion).
async function waitAnyStatus(page) {
  await page.waitFor(`!document.getElementById("status").hidden && document.getElementById("status").textContent !== ""`, { describe: "a status text after the profile save failed" });
  await page.settle();
  return statusView(page);
}

for (const [id, title, status, code, text, alertMessage] of [
  ["T37", "a failed profile save (500) is read out and focused", 500, undefined, PROFILE_SAVE_TEXT, "the profile 500 failure is not an alert"],
  ["T38", "a rejected profile save (400) is read out and focused", 400, undefined, PROFILE_400_TEXT, "the profile 400 failure is not an alert"],
]) {
  test(`${id} ${title} [F40-15]`, async () => {
    await withPage(async (page) => {
      await openSettings(page);
      await env.server.fail("/profile", "PUT", status, code);
      await submitProfile(page);
      const s = await waitStatus(page, text);
      assert.equal(s.hidden, false, "the status line is hidden");
      assert.equal(s.role, "alert", alertMessage);
      assert.equal(s.active, "status", `the profile ${status} failure focus must be on #status, got "${s.active}"`);
      assert.equal((await calls("PUT", "/profile")).length, 1, "the profile was not sent exactly once");
    });
  });
}

test("T39 a profile save after the data was deleted (410) is read out and focused [F40-15]", async () => {
  await withPage(async (page) => {
    await openSettings(page);
    await env.server.fail("/profile", "PUT", 410);
    await submitProfile(page);
    const s = await waitStatus(page, PROFILE_410_TEXT);
    assert.equal(s.hidden, false, "the status line is hidden");
    assert.equal(s.role, "alert", "the profile 410 notice is not an alert");
    assert.equal(s.active, "status", `the profile 410 notice focus must be on #status, got "${s.active}"`);
    assert.equal((await calls("PUT", "/profile")).length, 1, "the profile was not sent exactly once");
  });
});

test("T40 a profile save (410) whose reload fails ends on 讀取失敗, read out and focused [F40-15]", async () => {
  await withPage(async (page) => {
    await openSettings(page);
    await env.server.fail("/profile", "PUT", 410);
    await env.server.fail("/day", "GET", 500);
    // Same pattern as T35: hold the reload, move the focus away after the 410 notice, so only the 讀取失敗 message can bring it back.
    await env.server.delay("/day", "GET", { late: false });
    await submitProfile(page);
    try {
      await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(PROFILE_410_TEXT)}`, { describe: `status ${PROFILE_410_TEXT} after the 410` });
      await env.server.waitHeld(1);
      await page.eval(`document.activeElement.blur()`);
    } finally {
      await env.server.release(); // a red step must not leave the held GET behind for the next test
    }
    const s = await waitStatus(page, RELOAD_READ_FAILED);
    assert.equal(s.role, "alert", "the profile 410 reload-failed status is not an alert");
    assert.equal(s.active, "status", `the profile 410 reload-failed focus must be on #status, got "${s.active}"`);
  });
});

test("T41 an async failure does not steal focus from a field being typed in [F40-16]", async () => {
  await withPage(async (page) => {
    await openSettings(page);
    await env.server.fail("/day", "GET", 500);
    await env.server.delay("/day", "GET", { late: false });
    await submitProfile(page);
    try {
      await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the PUT" });
      await env.server.waitHeld(1);
      // The user starts changing the age while the reload is still pending.
      await page.eval(`(() => {
        const age = document.querySelector('#profile-form input[name="age"]');
        age.focus();
        age.value = "31";
      })()`);
    } finally {
      await env.server.release(); // a red step must not leave the held GET behind for the next test
    }
    await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(RELOAD_SAVED)}`, { describe: `status "${RELOAD_SAVED}" after the reload failed` });
    await page.settle();
    const v = await page.eval(`(() => {
      const a = document.activeElement;
      return { role: document.getElementById("status").getAttribute("role"), name: a && a.name, id: a && a.id, value: a && a.value };
    })()`);
    assert.equal(v.role, "alert", "the saved-but-reload-failed status is not an alert");
    assert.equal(v.name, "age", `focus was stolen from the field being typed in (active: "${v.id || v.name}")`);
    assert.equal(v.value, "31", "the typed value was lost");
  });
});

test("T42 a profile save whose erasure was incomplete (5002) is read out and focused [F40-15]", async () => {
  await withPage(async (page) => {
    await openSettings(page);
    await env.server.fail("/profile", "PUT", 500, 5002);
    await submitProfile(page);
    const s = await waitAnyStatus(page);
    assert.equal(s.text, PROFILE_5002_TEXT, `the profile 5002 failure text is "${s.text}"`);
    assert.equal(s.role, "alert", "the profile 5002 failure is not an alert");
    assert.equal(s.active, "status", `the profile 5002 failure focus must be on #status, got "${s.active}"`);
    assert.equal((await calls("PUT", "/profile")).length, 1, "the profile was not sent exactly once");
  });
});

// [F1226-30] A screen reader reads an alert only when the role is there before the words are written.
test("T43 a failure sentence is written into the status line after it became an alert [F1226-30]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval(`(() => {
      window.confirm = () => true;
      const s = document.getElementById("status");
      const text = Object.getOwnPropertyDescriptor(Node.prototype, "textContent");
      window.__writes = [];
      Object.defineProperty(s, "textContent", {
        configurable: true,
        get() { return text.get.call(this); },
        set(v) { window.__writes.push({ text: v, role: this.getAttribute("role") }); text.set.call(this, v); },
      });
    })()`);
    await env.server.fail("/meals/", "DELETE", 500);
    await page.click("#meal-list li button");
    await page.waitFor(`document.getElementById("status").textContent === "刪除失敗，請稍後再試"`, { describe: "the delete failure sentence" });
    const roles = await page.eval(`window.__writes.filter((w) => w.text === "刪除失敗，請稍後再試").map((w) => w.role)`);
    assert.deepEqual(roles, ["alert"], `the role at the moment the failure text was written must be alert, got ${JSON.stringify(roles)}`);
    assert.equal(await page.eval(`document.getElementById("sr-status").textContent`), "", "a failed delete must not be announced as done");
  });
});

// [F1226-31] Opening the form must leave the edited row's title and its form where the user can see them.
test("T44 opening the edit form of a lower row shows its title under the header and the form in the window [F1226-31]", async () => {
  await withPage(async (page) => {
    await page.session.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 500, deviceScaleFactor: 1, mobile: false });
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    await openForm(page, "meal-list", ":nth-child(2)");
    const m = await page.eval(`(() => {
      const row = document.querySelector("#meal-list li:nth-child(2)");
      const title = row.querySelector(".item-title").getBoundingClientRect();
      const form = row.querySelector(".edit-form");
      return { top: title.top, bottom: title.bottom, formTop: form.getBoundingClientRect().top, formIsActive: document.activeElement === form,
        headerBottom: document.querySelector(".top").getBoundingClientRect().bottom, innerHeight: window.innerHeight };
    })()`);
    assert.ok(m.top >= m.headerBottom, `the edited row's title is above the header's bottom edge: top ${m.top} < ${m.headerBottom}`);
    assert.ok(m.bottom <= m.innerHeight, `the edited row's title is below the window: bottom ${m.bottom} > ${m.innerHeight}`);
    assert.ok(m.formTop < m.innerHeight, `the edit form is below the window: top ${m.formTop} >= ${m.innerHeight}`);
    assert.equal(m.formIsActive, true, "the focus must stay on the form");
  });
});

// markRows / waitRedraw: the list is redrawn from scratch, so the marked rows disappear once the reload has rendered.
function markRows(page) {
  return page.eval(`document.querySelectorAll("#meal-list li").forEach((li) => { li.dataset.old = "1"; })`);
}

async function waitRedraw(page) {
  await page.waitFor(`!document.querySelector("#meal-list li[data-old]")`, { describe: "the meal list redrawn" });
  await page.settle();
}

function srStatus(page) {
  return page.eval(`(() => {
    const sr = document.getElementById("sr-status");
    if (!sr) return null;
    const r = sr.getBoundingClientRect();
    return { text: sr.textContent, role: sr.getAttribute("role"), width: r.width, height: r.height };
  })()`);
}

function changeScale(page, value) {
  return page.eval(`(() => {
    const select = document.querySelector("#meal-list li .scale select");
    select.value = ${JSON.stringify(value)};
    select.dispatchEvent(new Event("change", { bubbles: true }));
  })()`);
}

function focusIsOnMain(page) {
  return page.eval(`document.activeElement === document.querySelector("main")`);
}

function activeTagName(page) {
  return page.eval(`document.activeElement ? document.activeElement.tagName : "none"`);
}

// [F1226-32] A successful delete or scale change is read out by a hidden live region; the screen gains no words.
test("T45 a successful delete is announced to screen readers only [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    const before = await srStatus(page);
    assert.ok(before, "#sr-status must exist before the action");
    assert.equal(before.role, "status", "#sr-status must be a live status region");
    await markRows(page);
    await page.eval(`document.querySelectorAll("#meal-list li")[1].querySelector("button").click()`);
    await waitRedraw(page);
    const after = await srStatus(page);
    assert.equal(after.text, "已刪除", `the delete was not announced, #sr-status says "${after.text}"`);
    assert.ok(after.width <= 1 && after.height <= 1, `#sr-status must take no room on screen, it is ${after.width}x${after.height}`);
    assert.equal(await page.hidden("#status"), true, "the visible status line must stay hidden");

    // The next delete fails: the words of the first one must be gone.
    await env.server.fail("/meals/", "DELETE", 500);
    await page.eval(`document.querySelector("#meal-list li button").click()`);
    await page.waitFor(`document.getElementById("status").textContent === "刪除失敗，請稍後再試"`, { describe: "the delete failure sentence" });
    assert.equal((await srStatus(page)).text, "", "a failed delete must not leave the announcement of the earlier success");
  });
});

test("T46 a successful scale change is announced and a refused one is not [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await markRows(page);
    await changeScale(page, "1.5");
    await waitRedraw(page);
    const done = await srStatus(page);
    assert.equal(done?.text, "已更新份量", `the scale change was not announced, #sr-status says "${done?.text}"`);

    await env.server.fail("/meals/", "PATCH", 409);
    await changeScale(page, "2");
    await page.waitFor(`document.getElementById("status").textContent === "這筆剛在其他地方被修改，已重新載入，請再選一次份量"`, { describe: "the 409 sentence" });
    await page.settle();
    assert.equal((await srStatus(page)).text, "", "a refused scale change must not leave an announcement of success");
  });
});

// [F1226-32] The status line holds the focus after a save; hiding it must hand the focus to <main>, before any redraw.
test("T47 clearing a focused status line moves the focus to main [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await openForm(page, "meal-list");
    await setMealInput(page, MEAL_NAME, "改過的名字");
    await markRows(page);
    await submitForm(page, "meal-list");
    await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存 after the edit" });
    await waitRedraw(page);
    assert.equal(await page.eval("document.activeElement.id"), "status", "precondition: the focus is on the status line");
    // Hold the day reload so that only the status line's own code can have moved the focus.
    await page.eval(`(() => {
      const real = window.fetch;
      window.__held = [];
      window.fetch = (url, options) => String(url).startsWith("/api/v1/me/day")
        ? new Promise((resolve) => window.__held.push(() => resolve(real(url, options))))
        : real(url, options);
    })()`);
    await page.eval(`document.querySelectorAll("#meal-list li")[1].querySelector("button").click()`);
    await page.waitFor(`document.getElementById("status").hidden && window.__held.length > 0`, { describe: "the status line hidden while the reload is held" });
    const onMain = await focusIsOnMain(page);
    const tag = await activeTagName(page);
    await page.eval("window.__held.forEach((release) => release())");
    assert.equal(onMain, true, `hiding the focused status line must move the focus to main, it is on <${tag}>`);
  });
});

// [F1226-32] The row's own button or select is disabled and then redrawn away: the focus must not end up on <body>.
test("T49 deleting with the focus on the row's delete button leaves the focus on main [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await page.click('.tab[data-tab="records"]');
    await markRows(page);
    await page.eval(`(() => {
      const button = document.querySelectorAll("#meal-list li")[1].querySelector("button");
      button.focus();
      button.click();
    })()`);
    await waitRedraw(page);
    assert.equal(await focusIsOnMain(page), true, `after the delete the focus must be on main, it is on <${await activeTagName(page)}>`);
  });
});

test("T50 changing a scale with the focus on the select leaves the focus on main [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    await markRows(page);
    await page.eval(`document.querySelector("#meal-list li .scale select").focus()`);
    await changeScale(page, "1.5");
    await waitRedraw(page);
    assert.equal(await focusIsOnMain(page), true, `after the scale change the focus must be on main, it is on <${await activeTagName(page)}>`);
  });
});

// [F1226-32] Enter in a field submits the form while the field keeps the focus; the reload removes the form with it.
test("T51 saving with the focus in a field leaves the focus on main after the reload [F1226-32]", async () => {
  for (const outcome of [{ name: "success" }, { name: "409", status: 409 }, { name: "404", status: 404 }]) {
    await withPage(async (page) => {
      await page.openApp();
      await page.click('.tab[data-tab="records"]');
      await openForm(page, "meal-list");
      await page.eval(`document.querySelector("#meal-list .edit-form input").focus()`);
      if (outcome.status) await env.server.fail("/meals/", "PUT", outcome.status);
      await markRows(page);
      await submitForm(page, "meal-list");
      await waitRedraw(page);
      assert.equal(await focusIsOnMain(page), true, `${outcome.name}: after the reload the focus must be on main, it is on <${await activeTagName(page)}>`);
    });
  }
});

// [F1226-32] A reload that failed drops the pending focus move: a later redraw must not pull the focus to main.
test("T52 a failed reload after a delete does not move the focus on a later redraw [F1226-32]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval("window.confirm = () => true");
    await page.click('.tab[data-tab="records"]');
    await page.eval(`(() => {
      window.__fetch = window.fetch;
      window.fetch = (url, options) => String(url).startsWith("/api/v1/me/day")
        ? Promise.resolve(new Response("{}", { status: 500 }))
        : window.__fetch(url, options);
    })()`);
    await page.eval(`document.querySelectorAll("#meal-list li")[1].querySelector("button").click()`);
    await page.waitFor(`document.getElementById("status").textContent === "已刪除，但重新載入失敗，請稍後再試"`, { describe: "the reload failure sentence" });
    await page.settle();
    await page.eval("window.fetch = window.__fetch; document.activeElement.blur()");
    await markRows(page);
    await page.eval(`document.getElementById("day-prev").click()`);
    await waitRedraw(page);
    assert.equal(await activeTagName(page), "BODY", "the earlier delete must not move the focus on this redraw");
  });
});

// [F1226-34] A refused scale change answered at once: the select is still the active element but disabled, and is about to be redrawn.
test("T53 a 409 on a scale change with the focus on the select focuses the status line [F1226-34]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    await env.server.fail("/meals/", "PATCH", 409);
    await markRows(page);
    await page.eval(`(() => {
      const select = document.querySelector("#meal-list li .scale select");
      const real = Object.getOwnPropertyDescriptor(Document.prototype, "activeElement").get;
      select.focus();
      // The browser drops the focus of a disabled select a moment later; hold it as an answer without any delay would see it.
      Object.defineProperty(document, "activeElement", { configurable: true, get() { return select.isConnected && select.disabled && real.call(document) === document.body ? select : real.call(document); } });
    })()`);
    await changeScale(page, "1.5");
    await waitRedraw(page);
    assert.equal(await page.eval("document.activeElement.id"), "status", `the focus must be on the status line, it is on <${await activeTagName(page)}>`);
  });
});

test("T54 a refused save sent from an upper field shows its error inside the window [F1226-34]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    for (const status of [500, 400]) {
      if (!(await page.eval(`!!document.querySelector("#meal-list .edit-form")`))) await openForm(page, "meal-list");
      await page.eval(`(() => { const i = document.querySelector("#meal-list .edit-form input"); window.scrollTo(0, 0); i.focus({ preventScroll: true }); })()`);
      await env.server.clear();
      await env.server.fail("/meals/", "PUT", status);
      await page.eval(`document.querySelector("#meal-list .edit-form").requestSubmit()`);
      await page.waitFor(`document.querySelector("#meal-list .edit-error").textContent.includes(${status === 400 ? '"請確認欄位範圍"' : '"請稍後再試"'})`, { describe: `the ${status} sentence` });
      const box = await page.eval(`(() => { const r = document.querySelector("#meal-list .edit-error").getBoundingClientRect(); return { top: r.top, bottom: r.bottom, height: innerHeight }; })()`);
      assert.ok(box.top >= 0 && box.bottom <= box.height, `${status}: the error is outside the window: ${JSON.stringify(box)}`);
    }
  });
});

test("T55 the answer to a save does not take the focus from a control outside the form [F1226-34]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    await openForm(page, "meal-list");
    await markRows(page);
    await env.server.delay("/meals/", "PUT", { ms: 600 });
    await page.eval(`(() => {
      const form = document.querySelector("#meal-list .edit-form");
      form.querySelector("input").focus();
      form.requestSubmit();
      document.getElementById("theme-toggle").focus();
    })()`);
    await page.waitFor(`document.getElementById("status").textContent === "已儲存"`, { describe: "status 已儲存" });
    await waitRedraw(page);
    assert.equal(await page.eval("document.activeElement.id"), "theme-toggle", "the focus was taken from the control the user moved to");
  });
});

// [F1226-34] The reload after a save fails: that last message must not take the focus from where the user went meanwhile either.
for (const outcome of [
  { name: "saved", notice: "已儲存", last: RELOAD_SAVED },
  { name: "409", status: 409, notice: "這筆剛在其他地方被修改，已重新載入，請再編輯一次", last: RELOAD_READ_FAILED },
  { name: "404", status: 404, notice: "這筆已經不存在，已重新載入", last: RELOAD_READ_FAILED },
]) {
  test(`T56 ${outcome.name}: a failed reload does not take the focus from a control outside the form [F1226-34]`, async () => {
    await withPage(async (page) => {
      await page.openApp();
      await openForm(page, "meal-list");
      await setMealInput(page, MEAL_CALORIES, 480);
      if (outcome.status) await env.server.fail("/meals/", "PUT", outcome.status);
      await env.server.fail("/day", "GET", 500);
      await env.server.delay("/day", "GET", { late: false });
      await submitForm(page, "meal-list");
      try {
        await page.waitFor(`document.getElementById("status").textContent === ${JSON.stringify(outcome.notice)}`, { describe: `status ${outcome.notice}` });
        await env.server.waitHeld(1);
        await page.eval(`document.getElementById("theme-toggle").focus()`);
      } finally {
        await env.server.release(); // a red step must not leave the held GET behind for the next test
      }
      const s = await waitStatus(page, outcome.last);
      assert.equal(s.role, "alert", "the reload-failed status is not an alert");
      assert.equal(s.active, "theme-toggle", `the failed reload took the focus from the control the user moved to, it is on "${s.active}"`);
    });
  });
}

// [F1226-34] The header is sticky: an error scrolled to the very top of the window would be covered by it.
test("T57 a refused save answered after scrolling past the form shows its error below the header [F1226-34]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.click('.tab[data-tab="records"]');
    await openForm(page, "meal-list");
    await env.server.fail("/meals/", "PUT", 500);
    await env.server.delay("/meals/", "PUT", { late: false });
    await submitForm(page, "meal-list");
    let above;
    try {
      await env.server.waitHeld(1);
      above = await page.eval(`(() => {
        document.body.style.paddingBottom = "3000px";
        window.scrollTo(0, document.body.scrollHeight);
        return document.querySelector("#meal-list .edit-form").getBoundingClientRect().bottom;
      })()`);
    } finally {
      await env.server.release(); // a red step must not leave the held PUT behind for the next test
    }
    assert.ok(above < 0, `the form must be above the window before the answer, its bottom is at ${above}`);
    await page.waitFor(`document.querySelector("#meal-list .edit-error").textContent.includes("請稍後再試")`, { describe: "the 500 sentence" });
    const box = await page.eval(`(() => { const r = document.querySelector("#meal-list .edit-error").getBoundingClientRect(); return { top: r.top, bottom: r.bottom, header: document.querySelector(".top").getBoundingClientRect().bottom, height: innerHeight }; })()`);
    assert.ok(box.header > 0, `the header must be at the top of the window: ${JSON.stringify(box)}`);
    assert.ok(box.top >= box.header && box.bottom <= box.height, `the error is under the header: ${JSON.stringify(box)}`);
  });
});

// [F1226-34] The save button is disabled while the request is out, which drops its focus; the form stays open, so it gets it back.
for (const status of [500, 400]) {
  test(`T58 ${status}: a refused save sent from its button leaves the focus on the button [F1226-34]`, async () => {
    await withPage(async (page) => {
      await page.openApp();
      await page.click('.tab[data-tab="records"]');
      await openForm(page, "meal-list");
      await env.server.fail("/meals/", "PUT", status);
      await env.server.delay("/meals/", "PUT", { late: false });
      await page.eval(`(() => { const b = document.querySelector("#meal-list .edit-form button[type=submit]"); b.focus(); b.click(); })()`);
      try {
        await env.server.waitHeld(1);
        await page.waitFor(`document.activeElement === document.body`, { describe: "the disabled button to lose the focus" });
      } finally {
        await env.server.release(); // a red step must not leave the held PUT behind for the next test
      }
      await page.waitFor(`!document.querySelector("#meal-list .edit-error").hidden`, { describe: `the ${status} sentence` });
      const back = await page.eval(`document.activeElement === document.querySelector("#meal-list .edit-form button[type=submit]")`);
      assert.equal(back, true, `the focus must be back on the save button, it is on <${await activeTagName(page)}>`);
    });
  });
}

// [F1226-34] Same rule for the settings form: every sentence that can answer a profile save.
for (const [name, status, code, reloadFails, last] of [
  ["500", 500, undefined, false, PROFILE_SAVE_TEXT],
  ["400", 400, undefined, false, PROFILE_400_TEXT],
  ["410", 410, undefined, false, PROFILE_410_TEXT],
  ["5002", 500, 5002, false, PROFILE_5002_TEXT],
  ["410 then a failed reload", 410, undefined, true, RELOAD_READ_FAILED],
  ["saved then a failed reload", 0, undefined, true, RELOAD_SAVED],
]) {
  test(`T59 ${name}: the answer to a profile save does not take the focus from a control outside the form [F1226-34]`, async () => {
    await withPage(async (page) => {
      await openSettings(page);
      if (status) await env.server.fail("/profile", "PUT", status, code);
      if (reloadFails) await env.server.fail("/day", "GET", 500);
      await env.server.delay("/profile", "PUT", { late: false });
      await submitProfile(page);
      try {
        await env.server.waitHeld(1);
        await page.eval(`document.getElementById("theme-toggle").focus()`);
      } finally {
        await env.server.release(); // a red step must not leave the held PUT behind for the next test
      }
      const s = await waitStatus(page, last);
      assert.equal(s.role, "alert", "the profile answer is not an alert");
      assert.equal(s.active, "theme-toggle", `the answer to the profile save took the focus from the control the user moved to, it is on "${s.active}"`);
    });
  });
}

// [F1226-33] A workout saved with no duration shows 0 in the form and can be saved with only the calories changed.
test("T48 a workout with 0 minutes can be saved after changing only the calories [F1226-33]", async () => {
  await withPage(async (page) => {
    const day = structuredClone(DAY);
    Object.assign(day.workouts[0], { durationMin: 0, distanceKm: 0 });
    page.override((url) => url.pathname === "/api/v1/me/day", day);
    await page.openApp();
    const title = await page.text("#workout-list li .item-title");
    assert.ok(!title.includes("分鐘"), `a 0-minute workout must not show minutes, got "${title}"`);
    await openForm(page, "workout-list");
    const shown = await page.eval(`(() => {
      const inputs = document.querySelector("#workout-list li .edit-form").querySelectorAll("input");
      inputs[2].value = "250";
      inputs[2].dispatchEvent(new Event("input", { bubbles: true }));
      return inputs[0].value;
    })()`);
    await submitForm(page, "workout-list");
    await page.waitFor(
      `document.getElementById("status").textContent !== "" || (document.querySelector("#workout-list .edit-error") && !document.querySelector("#workout-list .edit-error").hidden)`,
      { describe: "an answer to the save" },
    );
    const puts = await calls("PUT", "/workouts/");
    assert.equal(puts.length, 1, `the save of a 0-minute workout must send one PUT, sent ${puts.length}`);
    const body = JSON.parse(puts[0].body);
    assert.deepEqual([body.durationMin, body.distanceKm, body.calories], [0, 0, 250], `unexpected body ${puts[0].body}`);
    assert.equal(shown, "0", `the duration field must show 0, got "${shown}"`);
  });
});
