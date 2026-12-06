#include <QApplication>
#include <QLabel>
#include <QProgressBar>
#include <QPropertyAnimation>
#include <QPushButton>
#include <QTimer>
#include <QDateTimeEdit>
#include <QLineEdit>
#include <QStyleHints>
#include <QTabWidget>
#include "widgetgallery.h"
int main(int argc, char **argv) {
    QApplication app(argc, argv);
    app.setStyle("Fusion");
    app.setCursorFlashTime(0);
    QGuiApplication::styleHints()->setColorScheme(Qt::ColorScheme::Light);
    if (app.arguments().contains("--gallery")) {
        WidgetGallery gallery;
        for (auto *timer : gallery.findChildren<QTimer *>()) timer->stop();
        gallery.findChild<QDateTimeEdit *>("dateTimeEdit")->setDateTime(QDateTime(QDate(2000, 1, 1), QTime(12, 0)));
        gallery.findChild<QTabWidget *>("bottomLeftTabWidget")->setCurrentIndex(1);
        auto *entry = gallery.findChild<QLineEdit *>("lineEdit");
        entry->setEchoMode(QLineEdit::Normal); entry->setText("Initial text");
        gallery.resize(1024, 768);
        gallery.show();
        return app.exec();
    }
    if (app.arguments().contains("--cursor")) {
        app.setCursorFlashTime(1000);
        QWidget window; window.resize(1024, 768); window.setWindowTitle("Qt caret");
        QLabel label("Blinking insertion caret", &window); label.setGeometry(20, 10, 650, 30);
        QLineEdit entry(&window); entry.setGeometry(20, 45, 650, 32);
        entry.setStyleSheet("QLineEdit { border: none; padding: 0px; }");
        window.show(); entry.setFocus();
        return app.exec();
    }
    if (app.arguments().contains("--timing")) {
        QWidget window;
        window.setWindowTitle("Qt timing controls"); window.resize(1024, 768);
        QPushButton animate("Animate", &window), delayed("Delayed redraw", &window);
        animate.setGeometry(20, 45, 230, 40); delayed.setGeometry(280, 45, 230, 40);
        QProgressBar progress(&window); progress.setGeometry(20, 120, 650, 30);
        progress.setRange(0, 100); progress.setValue(0);
        QLabel status("Ready", &window); status.setGeometry(20, 180, 650, 40);
        QPropertyAnimation animation(&progress, "value");
        animation.setDuration(350); animation.setStartValue(0); animation.setEndValue(100);
        QObject::connect(&animate, &QPushButton::clicked, &animation, [&] { animation.start(); });
        QObject::connect(&delayed, &QPushButton::clicked, &status, [&] {
            QTimer::singleShot(300, &status, [&] { status.setText("Delayed redraw complete"); });
        });
        window.show();
        return app.exec();
    }
    QLabel label("Starting Qt widget gallery");
    label.setWindowTitle("Startup splash"); label.resize(1024, 768); label.show();
    QTimer::singleShot(1500, &app, &QApplication::quit);
    return app.exec();
}
