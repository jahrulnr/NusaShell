# Slides

## Plan the story first

Write the slide titles alone, as full sentences that state the point: "Late deliveries
fell by half after the new route", not "Delivery results". Read in order, the titles
must tell the whole story. Fix the story before making slides.

- One message per slide. If the title needs "and", split it.
- Put the conclusion or the request on the first content slide, not the last.
- A deck to present has few words, with detail in the notes. A deck to read alone needs
  full sentences. Ask which when it is unclear; one deck rarely does both.
- Rough length: one to two minutes of speaking per slide.

## Build

With `python-pptx`:

- List the template's layouts and placeholders by index and name first. Fill
  placeholders; do not lay text boxes over them. Delete the placeholders you leave
  empty.
- The default template is 4:3, and changing the slide size does not move its layouts:
  everything stays crowded to the left. Start from a 16:9 template, or first rescale the
  placeholders in the master and in every layout you use.
- Measure from the slide size and keep one margin and one grid throughout. Align edges
  exactly; a few pixels off is visible when slides change.
- Body text 18 pt or larger when presented, 12 pt or larger when read. If it does not
  fit, cut words or split the slide; do not shrink the font.
- Text does not shrink to fit by itself: autofit is applied only when PowerPoint edits
  the box. Leave room.
- Use native charts and tables so the owner can edit them. Keep a picture's aspect ratio.
- Vary the layout with the content: comparison, sequence, single number, quote, image.
  Bullets on every slide is a document, not a deck.
- Copying slides between files loses layouts and media. Start from the file with the
  design and change its content.

## Check

Render every slide to an image and look at each one, then at all of them side by side:

- Text overflowing its shape, overlapping, or touching the edge.
- Titles that jump position between slides.
- Contrast of text over images and colors.
- Leftover "Click to add title", sample text, or an empty placeholder.
- Numbers that differ between a slide, its chart, and its notes.
