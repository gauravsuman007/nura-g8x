"""The "Hardware test" window of LG G8x Tweaks.

Runs `pkexec nura-hwtest` (root, output already stripped of personal details)
and saves what it prints, as the user, to Documents/G8x test results/.
"""
import json
import os
import subprocess
import time

from gi.repository import Adw, Gio, GLib, Gtk

RUNNER = '/usr/libexec/nura-hwtest'
ORDER = {'FAIL': 0, 'WARN': 1, 'PASS': 2, 'SKIP': 3}


def results_dir():
    base = (GLib.get_user_special_dir(GLib.UserDirectory.DIRECTORY_DOCUMENTS)
            or GLib.get_home_dir())
    return os.path.join(base, 'G8x test results')


def versions():
    pkgs = ('linux-nura-lg-mh2lm', 'device-lg-mh2lm', 'nura-g8x-tweaks',
            'gnome-shell-mobile', 'mesa')
    out = subprocess.run(['apk', 'list', '-I'], capture_output=True, text=True).stdout
    found = [l.split()[0] for l in out.splitlines() if l.rsplit('-', 2)[0] in pkgs]
    return found + ['kernel build: ' + os.uname().version]


def summary(records):
    count = {k: sum(r['status'] == k for r in records) for k in ORDER}
    return '%d passed, %d failed, %d warnings, %d skipped' % (
        count['PASS'], count['FAIL'], count['WARN'], count['SKIP'])


def report(records, complete):
    lines = ['LG G8x hardware test, %s' % time.strftime('%Y-%m-%d %H:%M')]
    lines += versions()
    lines += ['', summary(records) + ('' if complete else ' (INCOMPLETE RUN)'),
              'Suspend tests are not part of this run.', '']
    for r in sorted(records, key=lambda r: (ORDER[r['status']], r['n'])):
        lines.append('%-4s %s/%s: %s' % (r['status'], r['group'], r['id'], r['msg']))
    return '\n'.join(lines) + '\n'


class TestWindow(Adw.Window):
    def __init__(self, parent):
        super().__init__(title='Hardware Test', transient_for=parent)
        self.set_default_size(420, 760)
        self.records, self.rows, self.proc = [], [], None
        view = Adw.ToolbarView()
        view.add_top_bar(Adw.HeaderBar())
        page = Adw.PreferencesPage()

        top = Adw.PreferencesGroup(description=(
            'Takes several minutes. It plays sounds, vibrates, lights the flash, '
            'uses the cameras and blinks the screen. Keep the phone unlocked, on '
            'the charger and on Wi-Fi. Suspend is not tested.'))
        self.status = Adw.ActionRow(title='Not running')
        self.button = Gtk.Button(label='Run', valign=Gtk.Align.CENTER)
        self.button.add_css_class('suggested-action')
        self.button.connect('clicked', lambda _b: self.start())
        self.status.add_suffix(self.button)
        top.add(self.status)
        self.progress = Gtk.ProgressBar(visible=False, margin_top=12)
        top.add(self.progress)
        page.add(top)

        self.found = Adw.PreferencesGroup(title='This run', visible=False)
        page.add(self.found)
        self.past = Adw.PreferencesGroup(title='Saved reports', description=(
            'In Documents/G8x test results. Addresses, network names, phone '
            'numbers and device IDs are removed; look through a report before '
            'you send it to the developer.'))
        folder = Gtk.Button(label='Open folder', valign=Gtk.Align.CENTER)
        folder.connect('clicked', lambda _b: self.open(results_dir()))
        self.past.set_header_suffix(folder)
        page.add(self.past)
        self.past_rows = []
        self.list_past()

        view.set_content(page)
        self.set_content(view)

    def open(self, path):
        os.makedirs(results_dir(), exist_ok=True)
        Gio.AppInfo.launch_default_for_uri(GLib.filename_to_uri(path), None)

    def list_past(self):
        for row in self.past_rows:
            self.past.remove(row)
        self.past_rows = []
        try:
            names = sorted((n for n in os.listdir(results_dir()) if n.endswith('.txt')),
                           reverse=True)
        except OSError:
            names = []
        for name in names[:10]:
            path = os.path.join(results_dir(), name)
            try:
                with open(path) as f:
                    sub = next((l.strip() for l in f if ' passed, ' in l), '')
            except OSError:
                continue
            row = Adw.ActionRow(title=name[:-4], subtitle=sub, activatable=True)
            row.add_suffix(Gtk.Image(icon_name='document-open-symbolic'))
            row.connect('activated', lambda _r, p=path: self.open(p))
            self.past.add(row)
            self.past_rows.append(row)

    def start(self):
        if self.proc:
            return
        try:
            self.proc = Gio.Subprocess.new(
                ['pkexec', RUNNER],
                Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_MERGE)
        except GLib.Error as e:
            self.status.set_title(e.message)
            return
        for row in self.rows:
            self.found.remove(row)
        self.records, self.rows = [], []
        self.path = None
        self.button.set_sensitive(False)
        self.status.set_title('Starting…')
        self.progress.set_fraction(0)
        self.progress.set_visible(True)
        self.stream = Gio.DataInputStream.new(self.proc.get_stdout_pipe())
        self.read()

    def read(self):
        self.stream.read_line_async(GLib.PRIORITY_DEFAULT, None, self.line)

    def line(self, stream, result):
        data, _length = stream.read_line_finish_utf8(result)
        if data is None:
            self.proc.wait_async(None, self.done)
            return
        try:
            r = json.loads(data)
            assert r['status'] in ORDER
        except (ValueError, KeyError, TypeError, AssertionError):
            self.read()
            return
        self.records.append(r)
        self.progress.set_fraction(r['n'] / r['total'])
        self.status.set_title('%d of %d done' % (r['n'], r['total']))
        self.status.set_subtitle('%s/%s' % (r['group'], r['id']))
        if r['status'] in ('FAIL', 'WARN'):
            row = Adw.ActionRow(title='%s: %s' % (r['status'], r['id']),
                                subtitle=r['msg'], use_markup=False)
            self.found.add(row)
            self.found.set_visible(True)
            self.rows.append(row)
        self.save(complete=r['n'] == r['total'])   # kept even if the app closes
        self.read()

    def save(self, complete):
        os.makedirs(results_dir(), exist_ok=True)
        if not self.path:
            self.path = os.path.join(results_dir(), time.strftime('%Y-%m-%d %H.%M.%S'))
        with open(self.path + '.txt', 'w') as f:
            f.write(report(self.records, complete))
        with open(self.path + '.jsonl', 'w') as f:
            f.writelines(json.dumps(r) + '\n' for r in self.records)

    def done(self, proc, result):
        proc.wait_finish(result)
        self.proc = None
        self.button.set_sensitive(True)
        self.progress.set_visible(False)
        total = self.records[-1]['total'] if self.records else 0
        if not self.records:
            self.status.set_title('The test did not run')
            self.status.set_subtitle('Authentication was cancelled or the test failed to start')
        else:
            full = len(self.records) == total
            self.status.set_title('Finished' if full else 'Stopped early')
            self.status.set_subtitle(summary(self.records))
        self.list_past()
