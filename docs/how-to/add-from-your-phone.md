# Add items from your phone

Wishbone installs to a phone's home screen and can receive links from the share
sheet, so adding something you're looking at in a shop's app or website takes a
few taps rather than copying a URL between apps.

The install works the same everywhere. Sharing does not: **Android supports web
share targets and iOS does not**, so iPhones need a one-time Shortcut. Both end
up at the same place.

## Install it (both platforms)

**Android, Chrome:** open Wishbone, then the ⋮ menu → *Add to Home screen* (or
accept the install prompt). It opens without browser chrome afterwards.

**iPhone, Safari:** open Wishbone, tap the Share button, then *Add to Home
Screen*. It must be Safari — Chrome on iOS cannot install web apps.

Sign in once after installing. Sessions last 30 days and renew as you use it,
so in practice you sign in a couple of times a year.

## Share a link to Wishbone

### Android

Already works once installed. In any app, share a product page and pick
**Wishbone** from the share sheet. It opens on the add-item form with the link
filled in and the lookup already running.

If Wishbone doesn't appear in the sheet, open the installed app once and try
again — Android registers share targets on first launch.

### iPhone

iOS Safari has no web share target, so this needs a Shortcut. Once, per phone,
about two minutes:

1. Open the **Shortcuts** app → **+** → rename it *Add to Wishbone*.
2. Tap the ⓘ (info) at the bottom, turn on **Show in Share Sheet**, and under
   *Share Sheet Types* leave only **URLs** and **Safari web pages**.
3. Add the action **Open URLs**.
4. Set the URL to your Wishbone address followed by `/share-target?url=`, then
   insert the **Shortcut Input** variable at the end. It should read:

   ```
   https://YOUR-WISHBONE-HOST/share-target?url=[Shortcut Input]
   ```

5. Done. Now sharing any page from Safari (or most apps) offers *Add to
   Wishbone*, which opens the add-item form with the lookup running.

The Shortcut needs building once on each iPhone. You can send a finished
Shortcut to family members through Messages or iCloud sharing, which is much
easier than talking someone through the steps — build it once and share the
file.

## What happens to the link

Whichever route it arrives by, `/share-target` does the same thing:

- **One list** — straight to its add-item form.
- **Several lists** — asks which, then the same form.
- **No lists yet** — says so and sends you to make one, rather than silently
  dropping the link.
- **Signed out** — sign-in first, then on to the form. The link survives.

The form arrives with the link filled in and the lookup already running, so
usually you check the title, maybe fix the price, and save. If the shop
publishes nothing readable, type what you know — a hand-entered item is not a
second-class item.

## Add a picture with the camera

Something with no link — a handmade thing, a shop shelf, the exact mug a friend
has — can still have a picture. On a phone or tablet the item form shows two
buttons under **Picture**:

- **Take a photo** opens the camera directly.
- **Choose a picture** opens the photo library or files.

A desktop shows only the second; a computer's file chooser is what it would
open anyway. A photo over the 5 MB limit is made smaller on the phone before it
is sent, and every photo is stored the right way up. If a picture still cannot
be used, the item is saved without it and the message at the top of the list
says why.

## Scan a barcode

For something you are holding, when whoever runs your Wishbone has switched this
on (`WISHBONE_BARCODE_ENABLED`, see
[Configuration](../reference/configuration.md#barcode-lookup)):

1. Open a list, tap **Add item**, then **Scan a barcode**.
2. Allow the camera when the browser asks, and hold it steady with the whole
   barcode in the picture. It closes by itself once it has read the number.
3. Check that the form describes the right item, **including size and color**.
   Add the price and a link yourself if you want them, then save.

Nothing is added to the list until you save.

No camera, or permission refused? Type the digits printed under the barcode and
tap **Look up the number**. Include any small digits at either end: there should
be 8, 12 or 13. The camera needs Wishbone to be open over https; typing does not.

Some eight-digit numbers are valid in two numbering systems, and Wishbone asks
which one yours is. If several products share a number it asks you to pick. Many
products are not in the database at all, and the free service allows about a
hundred lookups a day for the whole family. In each case the message says so, and
the form can be filled in by hand.

**What is sent where:** the barcode number goes from the Wishbone server to
[UPCitemdb](https://www.upcitemdb.com/), with nothing about who asked. Camera
images stay on your device: they are read there and never uploaded.

## What is deliberately not cached

The installed app registers a service worker, which is what makes it
installable and makes the shell load quickly. It caches **only** static files:
the stylesheet, scripts and icons, and the barcode reader once you have used it.

No wishlist page, item picture or claim is ever cached. On a shared family
phone, a cached list could show someone a list they were never shared, or show
a claim that has since been released. Everything except static assets goes to
the network every time.

The practical consequence: Wishbone does not work offline. That is intentional
— an offline wishlist would either be stale or a privacy problem, and usually
both.
