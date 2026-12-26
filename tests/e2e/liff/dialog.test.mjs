// [F303-13] Dialog behaviour of the delete-account sheet and the region picker, driven through real key events.
import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { startEnv } from "./lib/harness.mjs";

let env;

before(async () => {
  env = await startEnv();
});

after(async () => {
  await env?.stop();
});

const DELETE_BOX = "#delete-confirm";
const PICKER_BOX = "#picker";
const BACKGROUND = ['document.querySelector("#app > header.top")', 'document.querySelector("#app > main")'];

// Run body with a fresh tab and always dispose it.
async function withPage(body) {
  const page = await env.newPage();
  try {
    await body(page);
  } finally {
    await page.close();
  }
}

async function openDeleteDialog(page) {
  await page.openApp();
  await page.click('.tab[data-tab="settings"]');
  await page.click("#delete-open");
  await page.waitFor(`!document.querySelector("${DELETE_BOX}").hidden`, { describe: "delete dialog open" });
}

async function openPicker(page) {
  await page.openApp();
  await page.click('.tab[data-tab="settings"]');
  await page.click("#alert-weather-edit");
  await page.waitFor(`!document.querySelector("${PICKER_BOX}").hidden && !!document.querySelector("#picker-body .picker-county")`, {
    describe: "region picker open with the county list loaded",
  });
}

async function backgroundInert(page) {
  return page.eval(`[${BACKGROUND.map((n) => `${n}.inert`).join(", ")}]`);
}

// Press a key n times; after each press the focus must still be inside the box and be the expected element.
async function pressAndExpect(page, box, key, shift, expected, label) {
  for (let i = 0; i < expected.length; i++) {
    await page.key(key, { shift });
    const at = await page.activeElement(box);
    assert.ok(at.inside, `${label} #${i + 1}: focus left the dialog (activeElement=${at.desc})`);
    assert.equal(at.id, expected[i], `${label} #${i + 1}: focus moved to the wrong element in the dialog`);
  }
}

test("T01 Tab and Shift+Tab cycle inside the delete dialog [F303-13]", async () => {
  await withPage(async (page) => {
    await openDeleteDialog(page);
    const start = await page.activeElement(DELETE_BOX);
    assert.equal(start.id, "delete-cancel", `the safe button must hold focus on open (activeElement=${start.desc})`);
    // Two focusable buttons: cancel (first) and confirm (last). Tab from the last wraps to the first.
    const forward = ["delete-ok", "delete-cancel", "delete-ok", "delete-cancel", "delete-ok", "delete-cancel", "delete-ok"];
    await pressAndExpect(page, DELETE_BOX, "Tab", false, forward, "Tab");
    // Shift+Tab from the first wraps to the last.
    const backward = ["delete-cancel", "delete-ok", "delete-cancel", "delete-ok", "delete-cancel", "delete-ok", "delete-cancel"];
    await pressAndExpect(page, DELETE_BOX, "Tab", true, backward, "Shift+Tab");
  });
});

test("T02 Escape closes the delete dialog and focus returns to the opener [F303-13]", async () => {
  await withPage(async (page) => {
    await openDeleteDialog(page);
    await page.key("Escape");
    const hidden = await page.hidden(DELETE_BOX);
    assert.equal(hidden, true, "Escape did not close the delete dialog (hidden=false)");
    const at = await page.activeElement("body");
    assert.equal(at.id, "delete-open", `focus must return to the button that opened the dialog (activeElement=${at.desc})`);
  });
});

test("T03 the page behind an open dialog is inert and wakes up on close [F303-13]", async () => {
  await withPage(async (page) => {
    await openDeleteDialog(page);
    assert.deepEqual(await backgroundInert(page), [true, true], "header and main must be inert while the dialog is open");
    await page.click("#delete-cancel");
    assert.equal(await page.hidden(DELETE_BOX), true, "cancel must close the dialog when no deletion is running");
    assert.deepEqual(await backgroundInert(page), [false, false], "header and main must be interactive again after the dialog closed");
  });
});

test("T04 the region picker traps focus, closes on Escape and gives focus back [F303-13]", async () => {
  await withPage(async (page) => {
    await openPicker(page);
    const start = await page.activeElement(PICKER_BOX);
    assert.ok(start.inside, `focus must move into the picker when it opens (activeElement=${start.desc})`);
    assert.deepEqual(await backgroundInert(page), [true, true], "header and main must be inert while the picker is open");
    // Shift+Tab from the first control wraps to the last one (the last action button); Tab from there wraps back.
    await page.key("Tab", { shift: true });
    const last = await page.activeElement(PICKER_BOX);
    assert.ok(last.inside, `Shift+Tab: focus left the dialog (activeElement=${last.desc})`);
    const lastLabel = await page.text("#picker-actions > :last-child");
    assert.equal(last.text, lastLabel, "Shift+Tab from the first control must land on the last one (the last action button)");
    await page.key("Tab");
    const first = await page.activeElement(PICKER_BOX);
    assert.ok(first.inside, `Tab: focus left the dialog (activeElement=${first.desc})`);
    assert.equal(first.id === "" && first.text.startsWith("台北市"), true, `Tab from the last control must land on the first county, got "${first.text}"`);
    await page.key("Escape");
    assert.equal(await page.hidden(PICKER_BOX), true, "Escape did not close the region picker (hidden=false)");
    const back = await page.activeElement("body");
    assert.equal(back.id, "alert-weather-edit", `focus must return to the control that opened the picker (activeElement=${back.desc})`);
    assert.deepEqual(await backgroundInert(page), [false, false], "header and main must be interactive again after the picker closed");
  });
});

// While DELETE /account is in flight the dialog is locked: neither cancel nor Escape may close it.
describe("T09 / T09b deletion in flight locks the dialog [F303-13]", () => {
  async function startDeletionAndHold(page) {
    await openDeleteDialog(page);
    await env.server.delay("/account", "DELETE", { late: false });
    await page.click("#delete-ok");
    await env.server.waitHeld(1);
  }

  async function finishDeletion(page) {
    await env.server.release();
    await page.waitFor(
      `!document.getElementById("gate").hidden && !document.getElementById("gate-deleted").hidden`,
      { describe: "consent gate with the deleted notice after the deletion finished" },
    );
    assert.equal(await page.hidden(DELETE_BOX), true, "the dialog must be closed once the deletion finished");
  }

  test("T09 cancel cannot close the dialog while the deletion is in flight [F303-13]", async () => {
    await withPage(async (page) => {
      await startDeletionAndHold(page);
      try {
        await page.click("#delete-cancel");
        await page.settle();
        assert.equal(
          await page.hidden(DELETE_BOX),
          false,
          "the dialog must stay open while deletion is in flight, but cancel closed it (hidden=true)",
        );
      } catch (err) {
        await env.server.release(); // a red assertion must not leave the held DELETE behind for the next test
        throw err;
      }
      await finishDeletion(page);
    });
  });

  test("T09b Escape closes an idle dialog but not one with a deletion in flight [F303-13]", async () => {
    await withPage(async (page) => {
      await openDeleteDialog(page);
      // Self-proof: Escape does close the dialog when nothing is running, so the later "stays open" means something.
      await page.key("Escape");
      assert.equal(await page.hidden(DELETE_BOX), true, "self-proof failed: Escape did not close the idle dialog (hidden=false)");
      await page.click("#delete-open");
      await page.waitFor(`!document.querySelector("${DELETE_BOX}").hidden`, { describe: "delete dialog reopened" });
      await env.server.delay("/account", "DELETE", { late: false });
      await page.click("#delete-ok");
      await env.server.waitHeld(1);
      await page.key("Escape");
      await page.settle();
      assert.equal(await page.hidden(DELETE_BOX), false, "Escape closed the dialog while the deletion was in flight (hidden=true)");
      await finishDeletion(page);
    });
  });
});

// [F37-14] Cancel unlocks again: after a failed deletion, and when the panel is reopened after a successful one.
async function deleteAccountViaUi(page) {
  await page.click('.tab[data-tab="settings"]');
  await page.click("#delete-open");
  await page.click("#delete-ok");
  await page.waitFor(`!document.getElementById("gate").hidden && !document.getElementById("gate-deleted").hidden`, {
    describe: "consent gate with the deleted notice",
  });
}

async function consentAgain(page) {
  await page.click("#consent-agree");
  await page.waitFor(`!document.getElementById("app").hidden && document.getElementById("status").hidden`, {
    describe: "app visible and the reload after consent finished",
  });
}

test("T09c cancel and confirm unlock after a failed deletion, and cancel then closes the dialog [F37-14]", async () => {
  await withPage(async (page) => {
    await openDeleteDialog(page);
    // Lock phase (the control for the unlock below): the held request keeps cancel disabled.
    await env.server.fail("/account", "DELETE", 500);
    await env.server.delay("/account", "DELETE", { late: false });
    await page.click("#delete-ok");
    await env.server.waitHeld(1);
    const lockedWhileHeld = await page.eval(`document.getElementById("delete-cancel").disabled`);
    await env.server.release(); // before any assertion, so a red run does not leave the held DELETE for the next test
    assert.equal(lockedWhileHeld, true, "control: cancel was not locked while the deletion was in flight");
    await page.waitFor(`!document.getElementById("delete-msg").hidden`, { describe: "the failure sentence in the delete dialog" });
    assert.equal(await page.text("#delete-msg"), "刪除失敗，請稍後再試");
    assert.equal(await page.hidden(DELETE_BOX), false, "the dialog closed after a failed deletion");
    assert.equal(await page.eval(`document.getElementById("delete-cancel").disabled`), false, "cancel stayed disabled after a failed deletion");
    assert.equal(await page.eval(`document.getElementById("delete-ok").disabled`), false, "confirm stayed disabled after a failed deletion");
    const active = await page.activeElement(DELETE_BOX);
    assert.equal(active.id, "delete-ok", `focus must return to the confirm button after a failure (activeElement=${active.desc})`);
    await env.server.clear();
    await page.click("#delete-cancel");
    assert.equal(await page.hidden(DELETE_BOX), true, "cancel did not close the dialog after a failed deletion");
    const back = await page.activeElement("body");
    assert.equal(back.id, "delete-open", `focus must return to the control that opened the dialog (activeElement=${back.desc})`);
  });
});

test("T09d cancel is unlocked when the delete panel is reopened after a successful deletion [F37-14]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval(`document.getElementById("sr-status").textContent = "已刪除"`);
    await deleteAccountViaUi(page);
    // [F1226-32] Nothing of the erased account's last action is left in the hidden live region.
    assert.equal(await page.eval(`document.getElementById("sr-status").textContent`), "", "the announcement was left behind after the account deletion");
    assert.equal(
      await page.eval(`document.getElementById("delete-cancel").disabled`),
      true,
      "precondition: cancel is locked after a successful deletion",
    );
    await consentAgain(page);
    await page.click('.tab[data-tab="settings"]');
    await page.click("#delete-open");
    await page.waitFor(`!document.querySelector("${DELETE_BOX}").hidden`, { describe: "delete dialog reopened after the deletion" });
    assert.equal(await page.eval(`document.getElementById("delete-cancel").disabled`), false, "cancel is still disabled after reopening the panel");
    assert.equal(await page.eval(`document.getElementById("delete-ok").disabled`), false, "confirm is still disabled after reopening the panel");
    assert.equal(await page.hidden("#delete-msg"), true, "the old failure sentence is still shown");
    assert.equal(await page.text("#delete-msg"), "", "the old failure sentence text was not cleared");
    const active = await page.activeElement(DELETE_BOX);
    assert.equal(active.id, "delete-cancel", `focus must start on cancel (activeElement=${active.desc})`);
  });
});

// [F37-12] FE30-01 focus probes: the picker keeps focus when it redraws, Tab cannot leave a locked dialog, and the focus
// fallback chain lands on the next usable element and finally on <main>.
async function activeTag(page) {
  return page.eval(`(() => { const a = document.activeElement; return { tag: a ? a.tagName : "none", id: a ? a.id : "" }; })()`);
}

test("T30a the picker keeps focus inside the panel when tapping a county redraws the list [F37-12]", async () => {
  await withPage(async (page) => {
    await openPicker(page);
    await page.eval(`document.querySelector("#picker-body .picker-county").click()`);
    await page.waitFor(`document.getElementById("picker-title").textContent === "台北市"`, { describe: "the county view of the picker" });
    const active = await page.activeElement(PICKER_BOX);
    assert.equal(active.inside, true, `focus fell out of the picker after the list was redrawn (activeElement=${active.desc})`);
    assert.notEqual(active.desc, "body", "focus fell to body after the list was redrawn");
  });
});

test("T30b Tab and Shift+Tab stay inside the delete dialog while every button is disabled [F37-12]", async () => {
  await withPage(async (page) => {
    await openDeleteDialog(page);
    await env.server.delay("/account", "DELETE", { late: false });
    await page.click("#delete-ok");
    await env.server.waitHeld(1);
    const bothDisabled = await page.eval(`document.getElementById("delete-ok").disabled && document.getElementById("delete-cancel").disabled`);
    const seen = [];
    if (bothDisabled) {
      for (const shift of [false, true]) {
        await page.key("Tab", { shift });
        seen.push({ key: shift ? "Shift+Tab" : "Tab", ...(await page.activeElement(DELETE_BOX)) });
      }
    }
    await env.server.release(); // before any assertion, so a red run does not leave the held DELETE for the next test
    assert.equal(bothDisabled, true, "precondition: both dialog buttons are disabled while the deletion is in flight");
    for (const a of seen) assert.equal(a.inside, true, `${a.key} moved focus out of the delete dialog (activeElement=${a.desc})`);
    await page.waitFor(`!document.getElementById("gate").hidden && !document.getElementById("gate-deleted").hidden`, { describe: "consent gate with the deleted notice" });
  });
});

test("T30c Escape on the picker sends focus to the next usable element when its opener is disabled [F37-12]", async () => {
  await withPage(async (page) => {
    await openPicker(page);
    await page.eval(`document.getElementById("alert-weather-edit").disabled = true`);
    await page.key("Escape");
    assert.equal(await page.hidden(PICKER_BOX), true, "Escape did not close the picker");
    const a = await activeTag(page);
    assert.equal(a.id, "alert-weather-switch", `focus must go to the weather switch, got ${a.tag}#${a.id}`);
  });
});

test("T30d Escape lands focus on main when nothing else in the fallback chain is usable [F37-12]", async () => {
  await withPage(async (page) => {
    await openPicker(page);
    await page.eval(`["alert-weather-edit", "alert-weather-switch", "alert-quake-switch", "delete-open"].forEach((id) => { document.getElementById(id).disabled = true; })`);
    await page.key("Escape");
    assert.equal(await page.hidden(PICKER_BOX), true, "Escape did not close the picker");
    const a = await activeTag(page);
    assert.equal(a.tag, "MAIN", `focus must end on <main>, got ${a.tag}#${a.id}`);
  });
});

test("T09e activeElement names the main fallback readably [F37-15]", async () => {
  await withPage(async (page) => {
    await page.openApp();
    await page.eval('document.querySelector("main").focus()');
    const main = await page.activeElement("#app");
    assert.equal(main.desc, "main (page content, tabindex=-1)", `a focused <main> must be named, got "${main.desc}"`);
    assert.equal(main.text, "", `a focused <main> must not quote the page text, got "${main.text}"`);
    // A button is described as before.
    await page.click('.tab[data-tab="settings"]');
    await page.eval('document.getElementById("delete-open").focus()');
    const button = await page.activeElement("#app");
    assert.equal(button.desc, "button#delete-open", `a focused button keeps its tag#id description, got "${button.desc}"`);
  });
});
