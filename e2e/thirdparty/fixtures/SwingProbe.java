import javax.swing.*;
import java.awt.*;

public final class SwingProbe {
    public static void main(String[] args) throws Exception {
        UIManager.setLookAndFeel(UIManager.getCrossPlatformLookAndFeelClassName());
        SwingUtilities.invokeLater(SwingProbe::open);
    }
    private static void open() {
        JFrame frame = new JFrame("Swing controls");
        frame.setDefaultCloseOperation(WindowConstants.EXIT_ON_CLOSE);
        JPanel panel = new JPanel(null);
        JTextField entry = new JTextField(); entry.setBounds(20, 45, 650, 32); panel.add(entry);
        entry.getCaret().setBlinkRate(Boolean.getBoolean("kago.cursor") ? 500 : 0);
        JTextArea text = new JTextArea(); text.getCaret().setBlinkRate(0);
        for (int i = 0; i < 80; i++) text.append(String.format("Line %02d\n", i));
        JScrollPane scroll = new JScrollPane(text); scroll.setBounds(20, 110, 650, 440); panel.add(scroll);
        JLabel status = new JLabel("Ready"); status.setBounds(20, 580, 650, 30); panel.add(status);
        JSlider slider = new JSlider(); slider.setBounds(20, 630, 650, 35); panel.add(slider);
        JPopupMenu popup = new JPopupMenu(); popup.add(new JMenuItem("Copy")); popup.add(new JMenuItem("Select all"));
        entry.setComponentPopupMenu(popup); text.setComponentPopupMenu(popup);
        JMenuBar bar = new JMenuBar(); JMenu menu = new JMenu("File"); menu.setMnemonic('F');
        JMenuItem about = new JMenuItem("About"); about.addActionListener(e -> JOptionPane.showMessageDialog(frame, "Swing dialog"));
        menu.add(about); bar.add(menu); frame.setJMenuBar(bar);
        String[] names = {"Dialog", "Second window", "Delayed redraw", "Animate"};
        for (int i = 0; i < names.length; i++) {
            final int action = i;
            JButton button = new JButton(names[i]); button.setBounds(740, 45 + i * 65, 230, 40); panel.add(button);
            button.addActionListener(e -> {
                if (action == 0) JOptionPane.showMessageDialog(frame, "Swing dialog");
                if (action == 1) { JFrame second = new JFrame("Second window"); second.add(new JLabel("Independent top-level")); second.setSize(400, 240); second.setVisible(true); }
                if (action == 2) { Timer timer = new Timer(300, event -> status.setText("Delayed redraw complete")); timer.setRepeats(false); timer.start(); }
                if (action == 3) { slider.setValue(0); Timer timer = new Timer(35, null); timer.addActionListener(event -> {slider.setValue(slider.getValue() + 10); if (slider.getValue() == 100) {timer.stop(); status.setText("Animation complete");}}); timer.start(); }
            });
        }
        frame.setContentPane(panel); frame.setSize(1024, 768); frame.setVisible(true); entry.requestFocusInWindow();
    }
}
