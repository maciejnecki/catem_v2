CATEM Windows app (catem.exe): build and run
=============================================

The Windows version of apps/catem_mac. It shows and stores the runs recorded
by the Pico 2 (apps/catem_pico). Details: SENSOR_APP.md Chapter 27.

Requirements
------------
- Windows 10 version 1809 or later, or Windows 11.
- Windows Terminal (recommended; it is built into Windows 11, and on
  Windows 10 it can be installed from the Microsoft Store).
- The Pico 2 with the catem_pico firmware, connected by USB. Windows installs
  its USB serial driver on its own; nothing extra is needed.


1. Install the compiler (once)
------------------------------
1. Download and install MSYS2 from https://www.msys2.org (keep the default
   folder, C:\msys64).
2. From the Start menu, open "MSYS2 UCRT64". Use this shell, not
   "MSYS2 MSYS" or "MINGW64".
3. Install gcc:
       pacman -S mingw-w64-ucrt-x86_64-gcc
   Answer Y when asked.


2. Copy the code to the PC
--------------------------
Unzip catem_win.zip anywhere. The catem_win folder holds everything the
build needs, including run.c/run.h and store.c/store.h (copies of the
shared code, used unchanged).


3. Build
--------
In the "MSYS2 UCRT64" shell, go to the catem_win folder and run the build
script. Windows drives appear as /c, /d, ... For example, if the folder is
C:\Users\<you>\catem_win:
    cd /c/Users/<you>/catem_win
    sh build.sh

The output is catem_win\catem.exe. A successful build prints nothing.
The build treats every warning as an error. If it stops with a message, send
the message on.

catem.exe runs on its own: it can be copied anywhere, and MSYS2 is not needed
to run it.


4. Run
------
1. Connect the Pico 2.
2. Open Windows Terminal (or cmd), go to the folder with catem.exe and run:
       catem.exe
   or, to use another data folder:
       catem.exe -d D:\catem_data
   Make the window at least 80 x 24; a wider window gives a finer graph.
3. The header shows [Pico COMn] once the Pico is found. "Pico not connected"
   means no Raspberry Pi USB serial port is present: check the cable, and that
   the Pico is not in BOOTSEL mode.

The data folder is "Documents\catem_runs" (it may be under OneDrive). It
holds settings.txt, unsaved.csv during a run, the saved run_..., cont_... and
timed_... files.

Keys: as on the Mac. Menu 1-6, q quit. Arrows in Settings and Review, Enter
to confirm a prompt or start a timed measurement. Ctrl-C quits the app at
any time; a run goes on on the Pico.

The app keeps Windows from sleeping while it runs. A laptop lid that is set
to "sleep" still sleeps: change that in the power settings for long runs.


If something looks wrong
------------------------
- The graph shows boxes or question marks instead of dots: the font has no
  braille characters. In Windows Terminal: Settings > your profile >
  Appearance > Font face, choose a font that has them (for example
  "DejaVu Sans Mono", which must be installed first).
- Colours or screen layout are garbled, or the app stops with
  "no VT support": use Windows Terminal, or update Windows 10 to 1809 or
  later.
- "The Pico rejected the command" or a firmware-mismatch note: reflash
  apps/catem_pico (SENSOR_APP.md Ch. 8.2) with the current firmware.


First test on a new PC (SENSOR_APP.md Ch. 27.4)
-----------------------------------------------
1. The build prints no warnings.
2. The header shows [Pico COMn].
3. Wiring and check (4, then c) gives PASS.
4. Continuous (2), Continuous raw (5) and Timed average (6) show a graph,
   and the keys and arrows work.
5. A short run at 20/s ends VERIFIED; Save writes run_... .csv.
6. A timed measurement writes a row to timed_... .csv.
7. Unplug and replug the USB in Continuous: the app reconnects.
8. Ctrl-C returns a normal console.
