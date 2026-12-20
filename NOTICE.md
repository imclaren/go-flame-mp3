# Licence and attribution

go-flame-mp3 is an independent Go port of [Granule](https://github.com/djschilling/granule-mp3) by David Schilling. Granule is a Rust port of [FLAME](https://github.com/marcoarment/flame) by Marco Arment, which builds on the work of the [LAME project](https://lame.sourceforge.io/) and its contributors. The upstream projects do not maintain this repository. The port was written with extensive AI assistance.

## Scope

Copyright (c) 2026 David Schilling and the Granule contributors, for Granule.

This project is free software. You may redistribute and modify it under the **GNU Library General Public License, version 2 or any later version** (`LGPL-2.0-or-later`), as published by the Free Software Foundation. See [COPYING](COPYING) for the full licence. Upstream copyrights and notices remain in effect.

The software comes without warranty, including any implied warranty of merchantability or fitness for a particular purpose. See COPYING for the full terms.

## Source and changes

- On 2026-12-20 Granule 0.4.0 was translated to Go in this repository. The port changes the data layout, the numerical kernels, the memory reuse and the scheduling. It replaces the Rust interfaces with Go interfaces. The Huffman tables and the filter coefficients were converted from the Rust source by a script.
- On 2026-12-18 and 2026-12-19 the Granule contributors adapted the C encoder to Rust and added detection of processor features.
- [FLAME at revision 1a4f065](https://github.com/marcoarment/flame/tree/1a4f0656f9f3759c3ede49cbb3b6e82d6f810f2d) contains modifications to LAME, based on LAME 4.1 beta 1, SVN revision 7153. The [FLAME licence declaration](https://github.com/marcoarment/flame/blob/1a4f0656f9f3759c3ede49cbb3b6e82d6f810f2d/README.md#license) covers the LAME library and the FLAME modifications.

## Upstream notices

The following notices refer to files in the [pinned libmp3lame source tree](https://github.com/marcoarment/flame/tree/1a4f0656f9f3759c3ede49cbb3b6e82d6f810f2d/lame/libmp3lame). Copyright remains with the respective authors.

| Source | Copyright |
|---|---|
| `newmdct.c` | 1999–2000 Takehiro Tominaga |
| `fft.c`, `fft_pvt.h` | 1988, 1993 Ron Mayer, 1999–2000 Takehiro Tominaga |
| `psymodel.c` | 1999–2000 Mark Taylor, 2001–2002 Naoki Shibata, 2000–2003 Takehiro Tominaga, 2000–2012 Robert Hegemann, 2000–2005 Gabriel Bouvigne and Alexander Leidinger |
| `encoder.c` | 1999 Mark Taylor, 2000–2002 Takehiro Tominaga, 2000–2011 Robert Hegemann, 2001 Gabriel Bouvigne and John Dahlstrom |
| `lame.c` | 1999–2000 Mark Taylor, 2000–2005 Takehiro Tominaga and Gabriel Bouvigne, 2000–2019 Robert Hegemann, 2000–2004 Alexander Leidinger |
| `presets.c` | 2002–2008 Gabriel Bouvigne, 2007–2012 Robert Hegemann |
| `util.c` | 1999 Albert L Faber, 2000–2005 Alexander Leidinger |
| `quantize.c` | 1999–2000 Mark Taylor, 1999–2003 Takehiro Tominaga, 2000–2019 Robert Hegemann, 2001–2005 Gabriel Bouvigne |
| `quantize_pvt.c` | 1999–2002 Takehiro Tominaga, 2000–2012 Robert Hegemann, 2001 Naoki Shibata, 2002–2005 Gabriel Bouvigne |
| `takehiro.c` | 1999–2005 Takehiro Tominaga, 2002–2005 Gabriel Bouvigne |
| `tables.c` | 1999 Albert L Faber |
| `reservoir.c` | 1999–2000 Mark Taylor |
| `bitstream.c` | 1999–2000 Mark Taylor, 1999–2002 Takehiro Tominaga |

## FFT and Hartley transform

The following notices are reproduced verbatim from FLAME's [fft.c](https://github.com/marcoarment/flame/blob/1a4f0656f9f3759c3ede49cbb3b6e82d6f810f2d/lame/libmp3lame/fft.c#L1-L39) and [fft_pvt.h](https://github.com/marcoarment/flame/blob/1a4f0656f9f3759c3ede49cbb3b6e82d6f810f2d/lame/libmp3lame/fft_pvt.h#L1-L7). They describe the upstream implementations and their history. The [licensing notes of Granule](https://github.com/djschilling/granule-mp3/blob/main/LICENSING.md) describe the questions that remain open about these rights.

```text
/*
 * Modified on 2026-12-11 and 2026-12-16 for FLAME
 * (https://github.com/marcoarment/flame): ARM NEON vectorization of the
 * split-radix FHT inner stages and paired fft_long() butterflies. See
 * CHANGES.patch.
 */
/*
** FFT and FHT routines
**  Copyright 1988, 1993; Ron Mayer
**      Copyright (c) 1999-2000 Takehiro Tominaga
**
**  fht(fz,n);
**      Does a hartley transform of "n" points in the array "fz".
**
** NOTE: This routine uses at least 2 patented algorithms, and may be
**       under the restrictions of a bunch of different organizations.
**       Although I wrote it completely myself; it is kind of a derivative
**       of a routine I once authored and released under the GPL, so it
**       may fall under the free software foundation's restrictions;
**       it was worked on as a Stanford Univ project, so they claim
**       some rights to it; it was further optimized at work here, so
**       I think this company claims parts of it.  The patents are
**       held by R. Bracewell (the FHT algorithm) and O. Buneman (the
**       trig generator), both at Stanford Univ.
**       If it were up to me, I'd say go do whatever you want with it;
**       but it would be polite to give credit to the following people
**       if you use this anywhere:
**           Euler     - probable inventor of the fourier transform.
**           Gauss     - probable inventor of the FFT.
**           Hartley   - probable inventor of the hartley transform.
**           Buneman   - for a really cool trig generator
**           Mayer(me) - for authoring this particular version and
**                       including all the optimizations in one package.
**       Thanks,
**       Ron Mayer; mayer@acuson.com
** and added some optimization by
**           Mather    - idea of using lookup table
**           Takehiro  - some dirty hack for speed up
*/
```

```text
/*
**  Fast Hartley transform, the part shared by its C and SSE2 forms
**  Copyright 1988, 1993; Ron Mayer
**      Copyright (c) 1999-2000 Takehiro Tominaga
**
**  The notice at the top of fft.c applies to this file.
*/
```
