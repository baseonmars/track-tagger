//go:build cgo

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include "_cgo_export.h"

@interface TTLauncher : NSObject <NSApplicationDelegate, NSWindowDelegate, NSTextFieldDelegate, NSTabViewDelegate>
@property(nonatomic, strong) NSWindow *window;
@property(nonatomic, strong) NSTabView *tabs;
@property(nonatomic) TTState sessionState;
@property(nonatomic, strong) NSTextField *source;
@property(nonatomic, strong) NSTextField *destination;
@property(nonatomic, strong) NSPopUpButton *mode;
@property(nonatomic, strong) NSGridRow *destinationRow;
@property(nonatomic, strong) NSTextField *modeHelp;
@property(nonatomic, strong) NSTextField *fileEffects;
@property(nonatomic, strong) NSButton *chooseSource;
@property(nonatomic, strong) NSButton *chooseDestination;
@property(nonatomic, strong) NSButton *start;
@property(nonatomic, strong) NSButton *stop;
@property(nonatomic, strong) NSButton *review;
@property(nonatomic, strong) NSButton *usDates;
@property(nonatomic, strong) NSButton *noteSuggestions;
@property(nonatomic, strong) NSButton *renameFLACFiles;
@property(nonatomic, strong) NSTextField *filenameFormat;
@property(nonatomic, copy) NSString *loadedFilenameFormat;
@property(nonatomic, strong) NSTextField *filenameExample;
@property(nonatomic, strong) NSTextField *formatHelp;
@property(nonatomic, strong) NSStackView *filenameOptions;
@property(nonatomic, strong) NSButton *showFormatHelp;
@property(nonatomic, strong) NSButton *saveFilenameFormat;
@property(nonatomic, strong) NSButton *resetFilenameFormat;
@property(nonatomic, strong) NSButton *updateChecksums;
@property(nonatomic, strong) NSButton *autoFFP;
@property(nonatomic, strong) NSTextField *status;
@property(nonatomic, strong) NSTextField *details;
@property(nonatomic, strong) NSTextField *reviewURL;
- (void)updateSessionSummary;
- (void)updateStartButton;
- (void)resizeForTab;
- (void)showState:(TTState)state url:(NSString *)url message:(NSString *)message;
@end

static TTLauncher *launcher;

@implementation TTLauncher

- (NSButton *)button:(NSString *)title action:(SEL)action {
    return [NSButton buttonWithTitle:title target:self action:action];
}

- (NSTextField *)folderField:(NSString *)label key:(NSString *)key {
    NSTextField *field = [NSTextField textFieldWithString:[NSUserDefaults.standardUserDefaults stringForKey:key] ?: @""];
    field.editable = NO;
    field.selectable = YES;
    field.lineBreakMode = NSLineBreakByTruncatingMiddle;
    field.placeholderString = @"Choose a folder";
    field.toolTip = field.stringValue;
    [field setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow forOrientation:NSLayoutConstraintOrientationHorizontal];
    [field setAccessibilityLabel:label];
    return field;
}

- (NSTextField *)helpLabel:(NSString *)text {
    NSTextField *label = [NSTextField wrappingLabelWithString:text];
    label.textColor = NSColor.secondaryLabelColor;
    return label;
}

- (NSTextField *)heading:(NSString *)text {
    NSTextField *label = [NSTextField labelWithString:text];
    label.font = [NSFont boldSystemFontOfSize:NSFont.systemFontSize];
    return label;
}

- (NSStackView *)verticalStack:(NSArray<NSView *> *)views spacing:(CGFloat)spacing {
    NSStackView *stack = [NSStackView stackViewWithViews:views];
    stack.orientation = NSUserInterfaceLayoutOrientationVertical;
    stack.alignment = NSLayoutAttributeLeading;
    stack.spacing = spacing;
    stack.translatesAutoresizingMaskIntoConstraints = NO;
    return stack;
}

- (NSTabViewItem *)tab:(NSString *)title containing:(NSStackView *)stack {
    NSTabViewItem *item = [[NSTabViewItem alloc] initWithIdentifier:title];
    item.label = title;
    NSView *page = [[NSView alloc] initWithFrame:NSZeroRect];
    item.view = page;
    [page addSubview:stack];
    [NSLayoutConstraint activateConstraints:@[
        [stack.leadingAnchor constraintEqualToAnchor:page.leadingAnchor constant:18],
        [stack.trailingAnchor constraintEqualToAnchor:page.trailingAnchor constant:-18],
        [stack.topAnchor constraintEqualToAnchor:page.topAnchor constant:16],
        [stack.bottomAnchor constraintLessThanOrEqualToAnchor:page.bottomAnchor constant:-16],
    ]];
    return item;
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    const CGFloat windowWidth = 620;
    const CGFloat contentInset = 20;
    self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, windowWidth, 462)
                                             styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable
                                               backing:NSBackingStoreBuffered
                                                 defer:NO];
    self.window.title = @"Track Tagger";
    self.window.delegate = self;
    self.window.restorable = NO;

    self.source = [self folderField:@"Music folder" key:@"Source"];
    self.destination = [self folderField:@"Copy destination" key:@"Destination"];
    self.chooseSource = [self button:@"Choose…" action:@selector(chooseSourceFolder:)];
    self.chooseDestination = [self button:@"Choose…" action:@selector(chooseDestinationFolder:)];
    [self.chooseSource setAccessibilityLabel:@"Choose music folder"];
    [self.chooseDestination setAccessibilityLabel:@"Choose copy destination"];
    self.mode = [[NSPopUpButton alloc] initWithFrame:NSZeroRect pullsDown:NO];
    [self.mode addItemsWithTitles:@[@"Preview", @"Write", @"Copy"]];
    [self.mode selectItemAtIndex:TTPreview];
    [self.mode setAccessibilityLabel:@"Mode"];
    self.mode.target = self;
    self.mode.action = @selector(modeChanged:);
    NSString *mode = [NSUserDefaults.standardUserDefaults stringForKey:@"Mode"];
    if (mode != nil && [self.mode indexOfItemWithTitle:mode] >= 0) {
        [self.mode selectItemWithTitle:mode];
    }

    [NSUserDefaults.standardUserDefaults registerDefaults:@{@"USDates": @YES}];
    self.usDates = [NSButton checkboxWithTitle:@"Use US format for ambiguous dates" target:self action:@selector(changeDatePreference:)];
    self.usDates.state = [NSUserDefaults.standardUserDefaults boolForKey:@"USDates"] ? NSControlStateValueOn : NSControlStateValueOff;
    self.noteSuggestions = [NSButton checkboxWithTitle:@"Offer suggestions from show notes" target:self action:@selector(changeNoteSuggestionPreference:)];
    self.noteSuggestions.state = [NSUserDefaults.standardUserDefaults boolForKey:@"NoteSuggestions"] ? NSControlStateValueOn : NSControlStateValueOff;
    self.renameFLACFiles = [NSButton checkboxWithTitle:@"Rename FLAC files" target:self action:@selector(changeRenamePreference:)];
    self.filenameFormat = [NSTextField textFieldWithString:@""];
    self.filenameFormat.delegate = self;
    [self.filenameFormat setContentCompressionResistancePriority:NSLayoutPriorityDefaultLow forOrientation:NSLayoutConstraintOrientationHorizontal];
    [self.filenameFormat setAccessibilityLabel:@"Filename format"];
    self.saveFilenameFormat = [self button:@"Save format" action:@selector(saveFormat:)];
    self.resetFilenameFormat = [self button:@"Restore default" action:@selector(resetFormat:)];
    NSStackView *formatControls = [NSStackView stackViewWithViews:@[
        [NSTextField labelWithString:@"Filename format"], self.filenameFormat, self.saveFilenameFormat, self.resetFilenameFormat,
    ]];
    formatControls.spacing = 8;
    self.filenameExample = [NSTextField wrappingLabelWithString:@""];
    self.filenameExample.lineBreakMode = NSLineBreakByCharWrapping;
    self.filenameExample.preferredMaxLayoutWidth = windowWidth - 2 * contentInset - 48;
    self.filenameExample.maximumNumberOfLines = 2;
    self.filenameExample.selectable = YES;
    self.formatHelp = [self helpLabel:@"%n uses automatic numbering, such as 01 or d2t01.\n%D disc/track   %s set/track   %t title   %a album   %d date   %e extension   %% percent\nUse %S %t.%e for combined Early Show and Late Show recordings."];
    self.formatHelp.hidden = YES;
    self.showFormatHelp = [self button:@"Show filename tokens" action:@selector(toggleFormatHelp:)];
    [self loadFilenameFormat];
    self.autoFFP = [NSButton checkboxWithTitle:@"Automatically create or rebuild .ffp files" target:self action:@selector(changeAutoFFPPreference:)];
    self.updateChecksums = [NSButton checkboxWithTitle:@"Automatically update verified checksums" target:self action:@selector(changeChecksumPreference:)];
    NSGridView *folders = [NSGridView gridViewWithViews:@[
        @[[NSTextField labelWithString:@"Music folder"], self.source, self.chooseSource],
        @[[NSTextField labelWithString:@"Processing mode"], self.mode, NSGridCell.emptyContentView],
        @[[NSTextField labelWithString:@"Copy destination"], self.destination, self.chooseDestination],
    ]];
    folders.columnSpacing = 12;
    folders.rowSpacing = 10;
    [folders columnAtIndex:0].xPlacement = NSGridCellPlacementLeading;
    [folders cellAtColumnIndex:1 rowIndex:0].xPlacement = NSGridCellPlacementFill;
    [folders cellAtColumnIndex:1 rowIndex:1].xPlacement = NSGridCellPlacementLeading;
    [folders cellAtColumnIndex:1 rowIndex:2].xPlacement = NSGridCellPlacementFill;
    self.destinationRow = [folders rowAtIndex:2];

    self.modeHelp = [self helpLabel:@""];
    self.fileEffects = [self helpLabel:@""];
    NSStackView *session = [self verticalStack:@[folders, self.modeHelp, self.fileEffects] spacing:14];
    self.filenameOptions = [self verticalStack:@[formatControls, self.filenameExample, self.showFormatHelp, self.formatHelp] spacing:8];
    NSStackView *settings = [self verticalStack:@[
        [self heading:@"Discovery and review"], self.usDates, self.noteSuggestions,
        [self heading:@"File changes"], self.renameFLACFiles, self.updateChecksums, self.autoFFP,
        self.filenameOptions,
    ] spacing:8];
    [settings setCustomSpacing:16 afterView:self.noteSuggestions];
    [settings setCustomSpacing:12 afterView:self.autoFFP];
    NSTabView *tabs = [[NSTabView alloc] initWithFrame:NSZeroRect];
    tabs.translatesAutoresizingMaskIntoConstraints = NO;
    [tabs addTabViewItem:[self tab:@"Session" containing:session]];
    [tabs addTabViewItem:[self tab:@"Settings" containing:settings]];
    self.tabs = tabs;
    tabs.delegate = self;

    self.start = [self button:@"Start" action:@selector(startService:)];
    self.stop = [self button:@"Stop" action:@selector(stopService:)];
    self.review = [self button:@"Open review" action:@selector(openReview:)];
    NSStackView *actions = [NSStackView stackViewWithViews:@[self.review, self.stop, self.start]];
    actions.spacing = 8;

    self.status = [self heading:@""];
    self.reviewURL = [NSTextField labelWithString:@""];
    self.reviewURL.selectable = YES;
    self.reviewURL.textColor = NSColor.secondaryLabelColor;
    NSStackView *state = [self verticalStack:@[self.status, self.reviewURL] spacing:3];
    NSView *footer = [[NSView alloc] initWithFrame:NSZeroRect];
    footer.translatesAutoresizingMaskIntoConstraints = NO;
    actions.translatesAutoresizingMaskIntoConstraints = NO;
    [footer addSubview:state];
    [footer addSubview:actions];

    self.details = [self helpLabel:@""];
    self.details.selectable = YES;
    self.details.lineBreakMode = NSLineBreakByCharWrapping;
    self.details.maximumNumberOfLines = 0;
    self.details.preferredMaxLayoutWidth = windowWidth - 2 * contentInset;
    self.details.translatesAutoresizingMaskIntoConstraints = NO;
    [self.details setContentHuggingPriority:NSLayoutPriorityRequired forOrientation:NSLayoutConstraintOrientationVertical];

    NSView *content = self.window.contentView;
    [content addSubview:tabs];
    [content addSubview:footer];
    [content addSubview:self.details];
    [NSLayoutConstraint activateConstraints:@[
        [tabs.leadingAnchor constraintEqualToAnchor:content.leadingAnchor constant:contentInset],
        [tabs.trailingAnchor constraintEqualToAnchor:content.trailingAnchor constant:-contentInset],
        [tabs.topAnchor constraintEqualToAnchor:content.topAnchor constant:contentInset],
        [tabs.bottomAnchor constraintEqualToAnchor:self.details.topAnchor constant:-8],
        [self.details.leadingAnchor constraintEqualToAnchor:tabs.leadingAnchor],
        [self.details.trailingAnchor constraintEqualToAnchor:tabs.trailingAnchor],
        [self.details.bottomAnchor constraintEqualToAnchor:footer.topAnchor constant:-8],
        [footer.leadingAnchor constraintEqualToAnchor:tabs.leadingAnchor],
        [footer.trailingAnchor constraintEqualToAnchor:tabs.trailingAnchor],
        [footer.bottomAnchor constraintEqualToAnchor:content.bottomAnchor constant:-contentInset],
        [footer.heightAnchor constraintGreaterThanOrEqualToConstant:30],
        [state.leadingAnchor constraintEqualToAnchor:footer.leadingAnchor],
        [state.centerYAnchor constraintEqualToAnchor:footer.centerYAnchor],
        [state.heightAnchor constraintLessThanOrEqualToAnchor:footer.heightAnchor],
        [actions.trailingAnchor constraintEqualToAnchor:footer.trailingAnchor],
        [actions.centerYAnchor constraintEqualToAnchor:footer.centerYAnchor],
        [actions.leadingAnchor constraintGreaterThanOrEqualToAnchor:state.trailingAnchor constant:12],
        [actions.heightAnchor constraintLessThanOrEqualToAnchor:footer.heightAnchor],
        [folders.widthAnchor constraintEqualToAnchor:session.widthAnchor],
        [self.modeHelp.widthAnchor constraintEqualToAnchor:session.widthAnchor],
        [self.fileEffects.widthAnchor constraintEqualToAnchor:session.widthAnchor],
        [self.filenameOptions.widthAnchor constraintEqualToAnchor:settings.widthAnchor],
        [formatControls.widthAnchor constraintEqualToAnchor:self.filenameOptions.widthAnchor],
        [self.formatHelp.widthAnchor constraintEqualToAnchor:self.filenameOptions.widthAnchor],
        [self.filenameExample.widthAnchor constraintEqualToAnchor:self.filenameOptions.widthAnchor],
    ]];

    [self showState:TTStopped url:@"" message:@""];
    self.renameFLACFiles.state = ttReadRenamePreference() > 0 ? NSControlStateValueOn : NSControlStateValueOff;
    self.updateChecksums.state = ttReadChecksumPreference() > 0 ? NSControlStateValueOn : NSControlStateValueOff;
    self.autoFFP.state = ttReadAutoFFPPreference() > 0 ? NSControlStateValueOn : NSControlStateValueOff;
    [self updateSessionSummary];
    [self.window center];
    [self.window makeKeyAndOrderFront:nil];
    if (@available(macOS 14.0, *)) {
        [NSApp activate];
    } else {
        [NSApp activateIgnoringOtherApps:YES];
    }
}

- (void)showState:(TTState)state url:(NSString *)url message:(NSString *)message {
    self.sessionState = state;
    NSArray *states = @[@"Stopped", @"Starting", @"Running", @"Stopping"];
    self.status.stringValue = [NSString stringWithFormat:@"%@ · %@", self.mode.titleOfSelectedItem, states[state]];
    self.reviewURL.stringValue = url;
    self.reviewURL.hidden = url.length == 0;
    self.details.stringValue = message;
    self.details.toolTip = message;
    BOOL stopped = state == TTStopped;
    BOOL canChooseDestination = stopped && self.mode.indexOfSelectedItem == TTCopy;
    self.usDates.enabled = stopped;
    self.noteSuggestions.enabled = stopped;
    self.renameFLACFiles.enabled = stopped;
    self.filenameFormat.enabled = stopped;
    self.saveFilenameFormat.enabled = stopped;
    self.resetFilenameFormat.enabled = stopped;
    self.updateChecksums.enabled = stopped;
    self.autoFFP.enabled = stopped;
    self.mode.enabled = stopped;
    self.source.enabled = stopped;
    self.chooseSource.enabled = stopped;
    self.destination.enabled = canChooseDestination;
    self.chooseDestination.enabled = canChooseDestination;
    self.stop.enabled = state == TTStarting || state == TTRunning;
    self.review.enabled = state == TTRunning;
    self.review.hidden = state != TTRunning;
    self.stop.hidden = stopped;
    [self updateStartButton];
    [self updateSessionSummary];
    [self resizeForTab];
}

- (void)tabView:(NSTabView *)tabView didSelectTabViewItem:(NSTabViewItem *)tabViewItem {
    [self updateStartButton];
    [self resizeForTab];
}

- (void)updateStartButton {
    BOOL canStart = self.sessionState == TTStopped && self.tabs.selectedTabViewItem == [self.tabs tabViewItemAtIndex:0];
    self.start.enabled = canStart;
    self.start.hidden = !canStart;
    self.window.defaultButtonCell = canStart ? (NSButtonCell *)self.start.cell : nil;
}

- (void)resizeForTab {
    BOOL session = self.tabs.selectedTabViewItem == [self.tabs tabViewItemAtIndex:0];
    CGFloat height = self.filenameOptions.hidden ? 324 : (self.formatHelp.hidden ? 442 : 498);
    if (session) {
        height = self.mode.indexOfSelectedItem == TTCopy ? 318 : 280;
    }
    if (self.details.stringValue.length > 0) {
        height += ceil(self.details.intrinsicContentSize.height);
    }
    NSRect frame = [self.window frameRectForContentRect:NSMakeRect(0, 0, self.window.contentView.bounds.size.width, height)];
    frame.origin.x = NSMinX(self.window.frame);
    frame.origin.y = NSMaxY(self.window.frame) - NSHeight(frame);
    [self.window setFrame:frame display:YES];
}

- (void)toggleFormatHelp:(id)sender {
    self.formatHelp.hidden = !self.formatHelp.hidden;
    self.showFormatHelp.title = self.formatHelp.hidden ? @"Show filename tokens" : @"Hide filename tokens";
    [self resizeForTab];
}

- (void)updateSessionSummary {
    NSInteger mode = self.mode.indexOfSelectedItem;
    self.destinationRow.hidden = mode != TTCopy;
    self.filenameOptions.hidden = self.renameFLACFiles.state != NSControlStateValueOn;
    self.fileEffects.hidden = mode == TTPreview;
    switch (mode) {
        case TTCopy:
            self.start.title = @"Start copying";
            self.modeHelp.stringValue = @"Copy and tag eligible recordings after files settle. Original files stay in place.";
            break;
        case TTWrite:
            self.start.title = @"Start updating originals";
            self.modeHelp.stringValue = @"Automatically tag eligible originals in place after files settle.";
            break;
        default:
            self.start.title = @"Start preview";
            self.modeHelp.stringValue = @"Review proposed changes without modifying your music.";
            break;
    }
    self.fileEffects.stringValue = [NSString stringWithFormat:@"FLAC renaming %@  ·  Verified checksums %@  ·  .ffp maintenance %@",
        self.renameFLACFiles.state == NSControlStateValueOn ? @"on" : @"off",
        self.updateChecksums.state == NSControlStateValueOn ? @"on" : @"off",
        self.autoFFP.state == NSControlStateValueOn ? @"on" : @"off"];
}

- (void)changeDatePreference:(id)sender {
    [NSUserDefaults.standardUserDefaults setBool:self.usDates.state == NSControlStateValueOn forKey:@"USDates"];
}

- (void)changeNoteSuggestionPreference:(id)sender {
    [NSUserDefaults.standardUserDefaults setBool:self.noteSuggestions.state == NSControlStateValueOn forKey:@"NoteSuggestions"];
}

- (void)changeRenamePreference:(id)sender {
    BOOL enabled = self.renameFLACFiles.state == NSControlStateValueOn;
    if (!ttSaveRenamePreference(enabled)) {
        self.renameFLACFiles.state = enabled ? NSControlStateValueOff : NSControlStateValueOn;
    }
    [self updateSessionSummary];
    [self resizeForTab];
}

- (void)loadFilenameFormat {
    char *format = ttReadFilenameFormat();
    self.loadedFilenameFormat = [NSString stringWithUTF8String:format];
    free(format);
    if (self.filenameFormat.currentEditor != nil) {
        [self.window makeFirstResponder:nil];
    }
    self.filenameFormat.stringValue = self.loadedFilenameFormat;
    [self updateFilenameExample];
}

- (NSString *)editedFilenameFormat {
    return self.filenameFormat.currentEditor.string ?: self.filenameFormat.stringValue;
}

- (void)updateFilenameExample {
    NSString *format = [self editedFilenameFormat];
    char *example = ttFilenameFormatExample((char *)format.UTF8String);
    self.filenameExample.stringValue = [NSString stringWithUTF8String:example];
    self.filenameExample.toolTip = self.filenameExample.stringValue;
    free(example);
}

- (void)controlTextDidChange:(NSNotification *)notification {
    [self updateFilenameExample];
}

- (void)saveFormat:(id)sender {
    NSString *format = [self editedFilenameFormat];
    if (ttSaveFilenameFormat((char *)format.UTF8String)) {
        [self loadFilenameFormat];
    }
}

- (void)resetFormat:(id)sender {
    if (ttSaveFilenameFormat(NULL)) {
        [self loadFilenameFormat];
    }
}

- (void)changeAutoFFPPreference:(id)sender {
    BOOL enabled = self.autoFFP.state == NSControlStateValueOn;
    if (!ttSaveAutoFFPPreference(enabled)) {
        self.autoFFP.state = enabled ? NSControlStateValueOff : NSControlStateValueOn;
    }
    [self updateSessionSummary];
}

- (void)changeChecksumPreference:(id)sender {
    BOOL enabled = self.updateChecksums.state == NSControlStateValueOn;
    if (!ttSaveChecksumPreference(enabled)) {
        self.updateChecksums.state = enabled ? NSControlStateValueOff : NSControlStateValueOn;
    }
    [self updateSessionSummary];
}

- (void)modeChanged:(id)sender {
    [NSUserDefaults.standardUserDefaults setObject:self.mode.titleOfSelectedItem forKey:@"Mode"];
    [self showState:TTStopped url:@"" message:@""];
}

- (void)chooseFolderForField:(NSTextField *)field key:(NSString *)key title:(NSString *)title {
    NSOpenPanel *panel = [NSOpenPanel openPanel];
    panel.title = title;
    panel.prompt = @"Choose";
    panel.canChooseDirectories = YES;
    panel.canChooseFiles = NO;
    if (field.stringValue.length != 0) {
        panel.directoryURL = [NSURL fileURLWithPath:field.stringValue isDirectory:YES];
    }
    [panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse result) {
        if (result == NSModalResponseOK) {
            field.stringValue = panel.URL.path;
            field.toolTip = field.stringValue;
            [NSUserDefaults.standardUserDefaults setObject:field.stringValue forKey:key];
            [self showState:TTStopped url:@"" message:@""];
        }
    }];
}

- (void)chooseSourceFolder:(id)sender {
    [self chooseFolderForField:self.source key:@"Source" title:@"Choose music folder"];
}

- (void)chooseDestinationFolder:(id)sender {
    [self chooseFolderForField:self.destination key:@"Destination" title:@"Choose copy destination"];
}

- (void)startService:(id)sender {
    NSString *format = [self editedFilenameFormat];
    if (!self.filenameOptions.hidden && ![format isEqualToString:self.loadedFilenameFormat] && !ttSaveFilenameFormat((char *)format.UTF8String)) {
        [self.tabs selectTabViewItemAtIndex:1];
        [self.window makeFirstResponder:self.filenameFormat];
        return;
    }
    [self loadFilenameFormat];
    int renameFLACFiles = ttReadRenamePreference();
    if (renameFLACFiles < 0) {
        return;
    }
    self.renameFLACFiles.state = renameFLACFiles ? NSControlStateValueOn : NSControlStateValueOff;
    int updateChecksums = ttReadChecksumPreference();
    if (updateChecksums < 0) {
        return;
    }
    self.updateChecksums.state = updateChecksums ? NSControlStateValueOn : NSControlStateValueOff;
    NSString *source = self.source.stringValue;
    NSString *destination = self.destination.stringValue;
    int autoFFP = ttReadAutoFFPPreference();
    if (autoFFP < 0) {
        return;
    }
    self.autoFFP.state = autoFFP ? NSControlStateValueOn : NSControlStateValueOff;
    ttStart((char *)(source.length ? source.fileSystemRepresentation : ""),
            (char *)(destination.length ? destination.fileSystemRepresentation : ""),
            (int)self.mode.indexOfSelectedItem, self.usDates.state == NSControlStateValueOn,
            self.noteSuggestions.state == NSControlStateValueOn,
            renameFLACFiles, updateChecksums, autoFFP);
}

- (void)stopService:(id)sender { ttStop(); }
- (void)openReview:(id)sender { ttOpenReview(); }

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    return ttRequestQuit() ? NSTerminateLater : NSTerminateNow;
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
    [NSApp terminate:nil];
    return NO;
}

@end

static void setMainMenu(void) {
    NSMenu *menu = [[NSMenu alloc] init];
    NSMenuItem *appItem = [[NSMenuItem alloc] init];
    appItem.submenu = [[NSMenu alloc] initWithTitle:@"Track Tagger"];
    [appItem.submenu addItemWithTitle:@"Quit Track Tagger" action:@selector(terminate:) keyEquivalent:@"q"];
    [menu addItem:appItem];
    NSMenuItem *editItem = [[NSMenuItem alloc] init];
    editItem.submenu = [[NSMenu alloc] initWithTitle:@"Edit"];
    [editItem.submenu addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
    [editItem.submenu addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
    [editItem.submenu addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
    [menu addItem:editItem];
    NSApp.mainMenu = menu;
}

void ttRun(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
        setMainMenu();
        launcher = [[TTLauncher alloc] init];
        NSApp.delegate = launcher;
        [NSApp run];
    }
}

void ttPost(uintptr_t handle) {
    @autoreleasepool {
        CFRunLoopRef loop = CFRunLoopGetMain();
        // AppKit waits in a modal run loop after NSTerminateLater.
        NSArray *modes = @[NSRunLoopCommonModes, NSModalPanelRunLoopMode];
        CFRunLoopPerformBlock(loop, (__bridge CFArrayRef)modes, ^{ ttDispatch(handle); });
        CFRunLoopWakeUp(loop);
    }
}

void ttUpdate(int state, const char *url, const char *message) {
    [launcher showState:state url:@(url) message:@(message)];
}

int ttOpenURL(const char *url) {
    return [NSWorkspace.sharedWorkspace openURL:[NSURL URLWithString:@(url)]];
}

void ttFinishQuit(void) {
    [NSApp replyToApplicationShouldTerminate:YES];
}
